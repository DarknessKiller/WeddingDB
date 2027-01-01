package handlers

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"weddingdb/internal/models"
	"weddingdb/internal/repository"
	"weddingdb/internal/services"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

type AdminHandler struct {
	adminRepo   *repository.AdminRepo
	authService *services.AuthService
}

func NewAdminHandler(adminRepo *repository.AdminRepo, authService *services.AuthService) *AdminHandler {
	return &AdminHandler{adminRepo: adminRepo, authService: authService}
}

// revokeUserTokens ends the target's live sessions or fails the request. An
// admin action must not report success while the old session still works.
func (h *AdminHandler) revokeUserTokens(ctx context.Context, id uuid.UUID) error {
	if err := h.authService.RevokeUserTokens(ctx, id); err != nil {
		slog.ErrorContext(ctx, "revoke tokens failed", "user", id, "err", err)
		return fuego.HTTPError{Status: http.StatusServiceUnavailable, Title: "Failed to revoke user sessions; retry"}
	}
	return nil
}

// requireExistingWeddings rejects a grant set naming a wedding that does not
// exist: the grant row would dangle and the user would see no weddings at login.
// Call it before any write, so a bad id cannot strip existing grants.
func (h *AdminHandler) requireExistingWeddings(ctx context.Context, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	n, err := h.adminRepo.CountExistingWeddings(ctx, ids)
	if err != nil {
		slog.ErrorContext(ctx, "count weddings failed", "err", err)
		return fuego.InternalServerError{Title: "Failed to check weddings"}
	}
	if n != int64(len(ids)) {
		return fuego.BadRequestError{Title: "Invalid weddings: unknown wedding ID"}
	}
	return nil
}

type AdminRequest struct {
	Email    string   `json:"email"`
	Password string   `json:"password,omitempty"`
	Name     string   `json:"name"`
	Role     string   `json:"role"`
	Weddings []string `json:"weddings,omitempty"`
}

func (h *AdminHandler) List(c fuego.ContextNoBody) (any, error) {
	ctx := c.Context()
	if err := requireAdmin(ctx); err != nil {
		return nil, fuego.ForbiddenError{Title: err.Error()}
	}
	limit := 100
	cursor := c.QueryParam("cursor")
	if v := c.QueryParam("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 500 {
		limit = 500
	}
	users, err := h.adminRepo.List(ctx, cursor, limit)
	if err != nil {
		if errors.Is(err, repository.ErrInvalidCursor) {
			return nil, fuego.BadRequestError{Title: "Invalid cursor"}
		}
		return nil, err
	}
	var nextCursor string
	if len(users) > limit {
		nextCursor = users[limit-1].ID.String()
		users = users[:limit]
	}
	return map[string]any{"users": users, "nextCursor": nextCursor}, nil
}

func (h *AdminHandler) Create(c fuego.ContextWithBody[AdminRequest]) (any, error) {
	ctx := c.Context()
	if err := requireAdmin(ctx); err != nil {
		return nil, fuego.ForbiddenError{Title: err.Error()}
	}
	body, err := c.Body()
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	body.Email = strings.ToLower(strings.TrimSpace(body.Email))
	// Bare address only: a display-name form would be stored and never match at login.
	if body.Email == "" || !services.ValidGuestEmail(body.Email) {
		return nil, fuego.BadRequestError{Title: "Invalid email format"}
	}
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" {
		return nil, fuego.BadRequestError{Title: "Name is required"}
	}
	if err := services.ValidateAdminText(body.Name, body.Email); err != nil {
		return nil, fuego.BadRequestError{Title: err.Error()}
	}
	if err := validatePassword(body.Password); err != nil {
		return nil, err
	}
	// Validate role field
	if body.Role != "admin" && body.Role != "user" {
		body.Role = "user"
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, fuego.InternalServerError{Title: "Failed to hash password"}
	}
	var ids []uuid.UUID
	seen := make(map[uuid.UUID]struct{}, len(body.Weddings))
	for _, ws := range body.Weddings {
		id, err := DecodeID(ws)
		if err != nil {
			return nil, fuego.BadRequestError{Title: "Invalid weddings: invalid wedding ID"}
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if err := h.requireExistingWeddings(ctx, ids); err != nil {
		return nil, err
	}
	admin := &models.AdminUser{
		Email:    body.Email,
		Password: string(hash),
		Name:     body.Name,
		Role:     body.Role,
	}
	if err := h.adminRepo.CreateWithWeddings(ctx, admin, ids); err != nil {
		if isEmailUniqueViolation(err) {
			return nil, fuego.ConflictError{Title: "Email already registered"}
		}
		return nil, err
	}
	c.SetStatus(201)
	return admin, nil
}

func (h *AdminHandler) Delete(c fuego.ContextWithBody[any]) (any, error) {
	ctx := c.Context()
	if err := requireAdmin(ctx); err != nil {
		return nil, fuego.ForbiddenError{Title: err.Error()}
	}
	adminID := AdminIDFromContext(ctx)
	id, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	if id == adminID {
		return nil, fuego.BadRequestError{Title: "Cannot delete your own account"}
	}
	if _, err := h.adminRepo.FindByID(ctx, id); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// A retry after a failed post-delete revoke lands here: finish the revoke.
			if err := h.revokeUserTokens(ctx, id); err != nil {
				return nil, err
			}
			return nil, fuego.NotFoundError{Title: "User not found"}
		}
		slog.ErrorContext(ctx, "load user failed", "user", id, "err", err)
		return nil, fuego.InternalServerError{Title: "Failed to load user"}
	}
	// Revoke before deleting so a failed delete leaves the user logged out and
	// the admin can retry; the retry path above revokes again if the row is gone.
	// The post-delete revoke below covers a login between the two calls.
	if err := h.revokeUserTokens(ctx, id); err != nil {
		return nil, err
	}
	if err := h.adminRepo.Delete(ctx, id); err != nil {
		if errors.Is(err, repository.ErrLastAdmin) {
			return nil, fuego.BadRequestError{Title: "Cannot delete the last admin"}
		}
		return nil, err
	}
	// Revoke again: a login between the first revoke and the delete minted a
	// token at the bumped version, which would otherwise stay valid.
	if err := h.revokeUserTokens(ctx, id); err != nil {
		return nil, err
	}
	c.SetStatus(204)
	return nil, nil
}

type AssignWeddingsRequest struct {
	Weddings []string `json:"weddings"`
}

func (h *AdminHandler) AssignWeddings(c fuego.ContextWithBody[AssignWeddingsRequest]) (any, error) {
	ctx := c.Context()
	if err := requireAdmin(ctx); err != nil {
		return nil, fuego.ForbiddenError{Title: err.Error()}
	}
	body, err := c.Body()
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	id, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	admin, err := h.adminRepo.FindByID(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fuego.NotFoundError{Title: "Admin not found"}
	}
	if err != nil {
		slog.ErrorContext(ctx, "load user failed", "user", id, "err", err)
		return nil, fuego.InternalServerError{Title: "Failed to load user"}
	}
	kept := make(map[uuid.UUID]bool, len(body.Weddings))
	var ids []uuid.UUID
	for _, ws := range body.Weddings {
		wid, err := DecodeID(ws)
		if err != nil {
			return nil, fuego.BadRequestError{Title: "Invalid weddings: invalid wedding ID"}
		}
		// A repeated id would violate idx_user_wedding; grant it once.
		if kept[wid] {
			continue
		}
		kept[wid] = true
		ids = append(ids, wid)
	}
	if err := h.requireExistingWeddings(ctx, ids); err != nil {
		return nil, err
	}
	// Fetch the old grants so removing access can revoke live sessions. Without
	// them the revocation below cannot run, so the request fails instead of
	// leaving a removed wedding's token valid.
	oldWeddings, err := h.adminRepo.GetUserWeddings(ctx, admin.ID)
	if err != nil {
		return nil, err
	}
	removed := slices.ContainsFunc(oldWeddings, func(w models.WeddingEvent) bool { return !kept[w.ID] })
	// Refresh re-checks access, so the scoped token would die at its next
	// refresh; until then it still works. Revoke before the write so a failed
	// revoke can be retried: once the grants change, a retry sees no removal.
	if removed {
		if err := h.revokeUserTokens(ctx, admin.ID); err != nil {
			return nil, err
		}
	}
	if err := h.adminRepo.SetUserWeddings(ctx, admin.ID, ids); err != nil {
		return nil, fuego.InternalServerError{Title: "Failed to assign weddings"}
	}
	// Revoke again: a session scoped to the removed wedding between the first
	// revoke and the write would otherwise survive until its next refresh.
	// Only on removal: an unchanged save must not log the user out everywhere.
	// A retry after this revoke failed sees no removal and skips it; the session
	// raced in above then lives until its access token expires (15 min), since
	// refresh re-checks the grant.
	if removed {
		if err := h.revokeUserTokens(ctx, admin.ID); err != nil {
			return nil, err
		}
	}
	return admin, nil
}

func (h *AdminHandler) GetUserWeddings(c fuego.ContextNoBody) (any, error) {
	ctx := c.Context()
	if err := requireAdmin(ctx); err != nil {
		return nil, fuego.ForbiddenError{Title: err.Error()}
	}
	id, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	if _, err := h.adminRepo.FindByID(ctx, id); errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fuego.NotFoundError{Title: "User not found"}
	} else if err != nil {
		return nil, err
	}
	weddings, err := h.adminRepo.GetUserWeddings(ctx, id)
	if err != nil {
		return nil, err
	}
	return weddings, nil
}

type ResetPasswordRequest struct {
	Password string `json:"password"`
}

func (h *AdminHandler) ResetPassword(c fuego.ContextWithBody[ResetPasswordRequest]) (any, error) {
	ctx := c.Context()
	if err := requireAdmin(ctx); err != nil {
		return nil, fuego.ForbiddenError{Title: err.Error()}
	}
	body, err := c.Body()
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	if err := validatePassword(body.Password); err != nil {
		return nil, err
	}
	id, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	// Resetting your own password here would skip the current-password proof;
	// account owners use /api/auth/change-password instead.
	if id == AdminIDFromContext(ctx) {
		return nil, fuego.BadRequestError{Title: "Use change-password to change your own password"}
	}
	admin, err := h.adminRepo.FindByID(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fuego.NotFoundError{Title: "User not found"}
	}
	if err != nil {
		slog.ErrorContext(ctx, "load user failed", "user", id, "err", err)
		return nil, fuego.InternalServerError{Title: "Failed to load user"}
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(body.Password), bcrypt.DefaultCost)
	if err != nil {
		return nil, fuego.InternalServerError{Title: "Failed to hash password"}
	}
	// Revoke before setting the flag: it lets change-password skip the
	// current-password proof, so a pre-reset session must be dead first.
	if err := h.revokeUserTokens(ctx, id); err != nil {
		return nil, err
	}
	admin.Password = string(hash)
	admin.ForcePasswordChange = true
	if err := h.adminRepo.Update(ctx, admin); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fuego.NotFoundError{Title: "User not found"}
		}
		return nil, fuego.InternalServerError{Title: "Failed to update password"}
	}
	// Kill sessions minted under the old password. Report a revoke failure so the
	// admin retries; a reset that reports success while old sessions live is unsafe.
	if err := h.revokeUserTokens(ctx, id); err != nil {
		return nil, err
	}
	return map[string]any{"message": "Password updated"}, nil
}

type UpdateRoleRequest struct {
	Role string `json:"role"`
	// RevokeSessions lets a retry finish a role change whose post-write revoke
	// failed: the role is already stored, so only a revoke can close a session
	// minted with the old role in between.
	RevokeSessions bool `json:"revokeSessions"`
}

func (h *AdminHandler) UpdateRole(c fuego.ContextWithBody[UpdateRoleRequest]) (any, error) {
	ctx := c.Context()
	if err := requireAdmin(ctx); err != nil {
		return nil, fuego.ForbiddenError{Title: err.Error()}
	}
	body, err := c.Body()
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid request"}
	}
	if body.Role != "admin" && body.Role != "user" {
		return nil, fuego.BadRequestError{Title: "Role must be admin or user"}
	}
	id, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}
	// Prevent self-demotion
	callerID := AdminIDFromContext(ctx)
	if id == callerID && body.Role != "admin" {
		return nil, fuego.BadRequestError{Title: "Cannot change your own role"}
	}
	// Fetch user once for guard check and update
	admin, err := h.adminRepo.FindByID(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fuego.NotFoundError{Title: "User not found"}
	}
	if err != nil {
		slog.ErrorContext(ctx, "load user failed", "user", id, "err", err)
		return nil, fuego.InternalServerError{Title: "Failed to load user"}
	}
	if admin.Role == body.Role {
		// Nothing changes, so skip the write: re-sending the same role must not
		// end the target's sessions unless the caller asks for the retry revoke.
		if !body.RevokeSessions {
			return admin, nil
		}
		if err := h.revokeUserTokens(ctx, id); err != nil {
			return nil, err
		}
		return admin, nil
	}
	// Revoke before the write: a failed revoke must leave the stored role
	// untouched so the retry still sees a change and revokes. A revoke failure
	// after the write would make the retry a no-op and keep the old role claim
	// alive in a live token.
	if err := h.revokeUserTokens(ctx, id); err != nil {
		return nil, err
	}
	if err := h.adminRepo.UpdateRole(ctx, id, body.Role); err != nil {
		if errors.Is(err, repository.ErrLastAdmin) {
			return nil, fuego.BadRequestError{Title: "Cannot demote the last admin"}
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fuego.NotFoundError{Title: "User not found"}
		}
		return nil, fuego.InternalServerError{Title: "Failed to update role"}
	}
	admin.Role = body.Role
	// Revoke again so a login between the write and this response is closed too.
	// Report a revoke failure so the admin retries; the role is already stored.
	if err := h.revokeUserTokens(ctx, id); err != nil {
		return nil, err
	}
	return admin, nil
}

// RevokeUser bumps the target user's token version in Redis, invalidating all their active tokens.
func (h *AdminHandler) RevokeUser(c fuego.ContextNoBody) (any, error) {
	if err := requireAdmin(c.Context()); err != nil {
		return nil, fuego.ForbiddenError{Title: err.Error()}
	}

	callerID := AdminIDFromContext(c.Context())
	id, err := DecodeID(c.PathParam("id"))
	if err != nil {
		return nil, fuego.BadRequestError{Title: "Invalid ID"}
	}

	// Prevent self-revoke
	if id == callerID {
		return nil, fuego.BadRequestError{Title: "Cannot revoke your own tokens"}
	}

	// Verify user exists
	if _, err := h.adminRepo.FindByID(c.Context(), id); errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fuego.NotFoundError{Title: "User not found"}
	} else if err != nil {
		slog.ErrorContext(c.Context(), "load user failed", "user", id, "err", err)
		return nil, fuego.InternalServerError{Title: "Failed to load user"}
	}

	if err := h.authService.RevokeUserTokens(c.Context(), id); err != nil {
		return nil, fuego.InternalServerError{Title: "Failed to revoke user tokens"}
	}

	return map[string]any{"message": "User tokens revoked"}, nil
}
