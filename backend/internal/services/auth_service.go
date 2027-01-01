package services

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"weddingdb/internal/models"
	"weddingdb/internal/repository"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// MaxUserAccounts caps non-admin accounts so public self-registration cannot
// grow admin_users without bound.
const MaxUserAccounts = 1000

type AccessClaims struct {
	AdminID      uuid.UUID  `json:"sub"`
	WeddingID    *uuid.UUID `json:"wid,omitempty"`
	Role         string     `json:"role"`
	TokenVersion int        `json:"tv"`
	// ForcePasswordChange mirrors the admin flag at mint time, so the
	// middleware needs no database read. Setting or clearing the flag revokes
	// the user's sessions, so a stale value lives at most one access token.
	ForcePasswordChange bool `json:"fpc,omitzero"`
	jwt.RegisteredClaims
}

type AuthService struct {
	adminRepo   *repository.AdminRepo
	weddingRepo *repository.WeddingRepo
	tokenRepo   *repository.TokenRepo
	secret      []byte
	redisClient *redis.Client
	compareHash func([]byte, []byte) error
}

func NewAuthService(
	adminRepo *repository.AdminRepo,
	weddingRepo *repository.WeddingRepo,
	tokenRepo *repository.TokenRepo,
	secret string,
	redisClient *redis.Client,
) *AuthService {
	return &AuthService{
		adminRepo:   adminRepo,
		weddingRepo: weddingRepo,
		tokenRepo:   tokenRepo,
		secret:      []byte(secret),
		redisClient: redisClient,
		compareHash: bcrypt.CompareHashAndPassword,
	}
}

// LoginResult holds the data returned by Login.
type LoginResult struct {
	AccessToken         string
	RefreshToken        string
	Role                string
	Name                string
	Weddings            []models.WeddingEvent
	ForcePasswordChange bool
}

// dummyHash lets unknown-email logins spend the same bcrypt time as real ones.
// It only removes the login timing signal: register still answers 409 for a
// taken email, so account existence is not secret. Register is rate limited.
var dummyHash = sync.OnceValue(func() []byte {
	h, err := bcrypt.GenerateFromPassword([]byte("dummy-password"), bcrypt.DefaultCost)
	if err != nil {
		panic(fmt.Sprintf("dummy bcrypt hash: %v", err))
	}
	return h
})

func (s *AuthService) Login(ctx context.Context, email, password string) (*LoginResult, error) {
	// Postgres rejects a NUL byte or invalid UTF-8 with SQLSTATE 22021, which
	// would be reported as an outage. No account holds such an address, so it is
	// a wrong credential; the dummy compare keeps the timing flat.
	if !validText(email) {
		s.compareHash(dummyHash(), []byte(password)) //nolint:errcheck // timing equalizer only; result is always a mismatch
		return nil, ErrInvalidCredentials
	}
	admin, err := s.adminRepo.FindByEmail(ctx, email)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		s.compareHash(dummyHash(), []byte(password)) //nolint:errcheck // timing equalizer only; result is always a mismatch
		return nil, ErrInvalidCredentials
	}
	if err != nil {
		return nil, fmt.Errorf("find admin for login: %w", err)
	}
	// Read the version before the hash we verify: a reset that lands mid-login
	// writes the hash before its bump, so tokens minted here are already stale.
	tv, err := s.mintTokenVersion(ctx, admin.ID)
	if err != nil {
		return nil, fmt.Errorf("failed to read token version: %w", err)
	}
	if admin, err = s.adminRepo.FindByID(ctx, admin.ID); err != nil {
		return nil, fmt.Errorf("reload admin for login: %w", err)
	}
	if err := s.compareHash([]byte(admin.Password), []byte(password)); err != nil {
		return nil, ErrInvalidCredentials
	}
	accessToken, err := s.signAccessToken(admin, nil, tv)
	if err != nil {
		return nil, err
	}
	refresh, err := s.buildRefreshToken(admin.ID, nil, tv)
	if err != nil {
		return nil, err
	}
	if err := s.tokenRepo.Save(ctx, refresh); err != nil {
		return nil, err
	}
	return s.sessionResult(ctx, admin, accessToken, refresh.Token)
}

// sessionResult assembles the token payload shared by Login and Refresh.
func (s *AuthService) sessionResult(ctx context.Context, admin *models.AdminUser, accessToken, refreshToken string) (*LoginResult, error) {
	var (
		weddings []models.WeddingEvent
		err      error
	)
	if admin.Role == "admin" {
		weddings, err = s.weddingRepo.List(ctx)
	} else {
		weddings, err = s.adminRepo.GetUserWeddings(ctx, admin.ID)
	}
	if err != nil {
		return nil, fmt.Errorf("load weddings for admin %s: %w", admin.ID, err)
	}
	if weddings == nil {
		weddings = []models.WeddingEvent{}
	}
	return &LoginResult{
		AccessToken:         accessToken,
		RefreshToken:        refreshToken,
		Role:                admin.Role,
		Name:                admin.Name,
		Weddings:            weddings,
		ForcePasswordChange: admin.ForcePasswordChange,
	}, nil
}

// SelectWedding generates a new access token with the selected wedding embedded.
func (s *AuthService) SelectWedding(ctx context.Context, adminID uuid.UUID, refreshToken string, weddingID uuid.UUID) (string, error) {
	// Postgres rejects a NUL byte or invalid UTF-8 with SQLSTATE 22021, which
	// would read as an outage instead of a bad token.
	if !validText(refreshToken) {
		return "", ErrTokenRejected
	}
	// Version first: an unassign or role change that lands after these reads
	// bumps past tv, so the token minted below is already stale.
	tv, err := s.mintTokenVersion(ctx, adminID)
	if errors.Is(err, ErrTokenRejected) {
		return "", ErrAdminNotFound
	}
	if err != nil {
		return "", fmt.Errorf("failed to read token version: %w", err)
	}
	admin, err := s.adminRepo.FindByID(ctx, adminID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", ErrAdminNotFound
		}
		return "", fmt.Errorf("select wedding: find admin: %w", err)
	}
	// Verify access
	if admin.Role != "admin" {
		hasAccess, err := s.adminRepo.HasWeddingAccess(ctx, adminID, weddingID)
		if err != nil {
			return "", fmt.Errorf("select wedding: check access: %w", err)
		}
		if !hasAccess {
			return "", ErrNoWeddingAccess
		}
		// Persist the wedding scope onto the caller's refresh token so that
		// Refresh re-mints a scoped access token. Without this, the first
		// refresh after SelectWedding drops the wedding and the user gets 403
		// until they log in again. Admins keep a nil scope (all weddings).
		if err := s.tokenRepo.UpdateWeddingScope(ctx, adminID, refreshToken, weddingID); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				// No live refresh token to scope: the caller would receive a
				// session that forgets the wedding on its next refresh.
				return "", ErrTokenRejected
			}
			return "", fmt.Errorf("failed to persist wedding scope: %w", err)
		}
	}
	return s.signAccessToken(admin, &weddingID, tv)
}

// refreshGraceWindow is how long after a rotation a retry of the consumed token
// is answered with the same successor. It covers responses lost in transit and
// refreshes racing from two tabs, without which either one ends the session.
const refreshGraceWindow = 60 * time.Second

// Refresh returns a new LoginResult with fresh tokens.
// oldAccessToken is the previous access token (from Authorization header) — its JTI is blacklisted
// to prevent concurrent use after rotation.
func (s *AuthService) Refresh(ctx context.Context, refreshTokenStr string, oldAccessToken string) (*LoginResult, error) {
	// Postgres rejects a NUL byte or invalid UTF-8 with SQLSTATE 22021, which
	// would read as an outage instead of a bad credential.
	if !validText(refreshTokenStr) {
		return nil, fmt.Errorf("invalid refresh token: %w", ErrTokenRejected)
	}
	// Blacklist old access token JTI first — failure here leaves no token state mutated
	if oldAccessToken != "" {
		if oldClaims, err := s.parseTokenClaims(oldAccessToken); err == nil && oldClaims != nil {
			if err := s.BlacklistAccessToken(ctx, oldClaims); err != nil {
				return nil, fmt.Errorf("failed to blacklist old access token: %w", err)
			}
		}
	}

	token, err := s.tokenRepo.FindByToken(ctx, refreshTokenStr)
	if err != nil {
		return nil, lookupErr("find refresh token", err)
	}
	if token.RotatedAt != nil {
		return s.resumeRotation(ctx, token)
	}

	admin, err := s.adminRepo.FindByID(ctx, token.AdminID)
	if err != nil {
		return nil, lookupErr("find admin", err)
	}

	// The row carries the version it was minted under. A Rotate that committed
	// after a revoke bump can leave such a row behind; reject it here instead of
	// minting a successor for a session that is already over.
	tv, err := s.mintTokenVersion(ctx, admin.ID)
	if err != nil {
		return nil, err
	}
	if token.TokenVersion < tv {
		if _, err := s.tokenRepo.DeleteByToken(ctx, refreshTokenStr); err != nil {
			return nil, fmt.Errorf("failed to delete revoked refresh token: %w", err)
		}
		return nil, fmt.Errorf("session revoked: %w", ErrTokenRejected)
	}

	// Mint before consuming: if Redis or the token generator fails here, the
	// presented token stays usable and the client can simply retry.
	// Re-check wedding scope: the grant may have been revoked since mint.
	weddingID, err := s.activeWeddingScope(ctx, admin.ID, token.WeddingID)
	if err != nil {
		return nil, err
	}
	accessToken, err := s.signAccessToken(admin, weddingID, tv)
	if err != nil {
		return nil, err
	}
	replacement, err := s.buildRefreshToken(admin.ID, weddingID, tv)
	if err != nil {
		return nil, err
	}

	err = s.tokenRepo.Rotate(ctx, refreshTokenStr, replacement)
	if err == nil {
		// Rotate copied the scope as of the claim. If a wedding selection
		// committed after our read, mint for that scope; a failure here is
		// retried through the grace window, which re-reads the successor.
		if old, cur := token.WeddingID, replacement.WeddingID; (old == nil) != (cur == nil) || (old != nil && *old != *cur) {
			if weddingID, err = s.activeWeddingScope(ctx, admin.ID, cur); err != nil {
				return nil, err
			}
			if accessToken, err = s.signAccessToken(admin, weddingID, tv); err != nil {
				return nil, err
			}
		}
		if err := s.discardIfRevoked(ctx, admin.ID, replacement.Token, replacement.TokenVersion); err != nil {
			return nil, err
		}
		return s.sessionResult(ctx, admin, accessToken, replacement.Token)
	}
	if !errors.Is(err, repository.ErrTokenClaimed) {
		return nil, fmt.Errorf("failed to rotate refresh token: %w", err)
	}
	// Another caller rotated it between our read and our claim — serve the
	// successor instead of failing one of the two.
	current, err := s.tokenRepo.FindByToken(ctx, refreshTokenStr)
	if err != nil {
		return nil, lookupErr("find claimed refresh token", err)
	}
	if current.RotatedAt == nil {
		return nil, fmt.Errorf("claimed token not rotated: %w", ErrTokenRejected)
	}
	return s.resumeRotation(ctx, current)
}

// resumeRotation answers a retry of an already-rotated token with the same
// successor, inside the grace window. Outside it the token counts as replayed.
func (s *AuthService) resumeRotation(ctx context.Context, consumed *models.RefreshToken) (*LoginResult, error) {
	if consumed.RotatedAt == nil || consumed.ReplacedBy == nil || time.Since(*consumed.RotatedAt) > refreshGraceWindow {
		return nil, fmt.Errorf("refresh token replayed: %w", ErrTokenRejected)
	}
	replacement, err := s.tokenRepo.FindByToken(ctx, *consumed.ReplacedBy)
	if err != nil {
		return nil, lookupErr("find successor token", err)
	}
	admin, err := s.adminRepo.FindByID(ctx, replacement.AdminID)
	if err != nil {
		return nil, lookupErr("find admin", err)
	}

	// The successor must not be older than the live version; otherwise it was minted
	// before a revoke bump and the session is already over.
	current, err := s.mintTokenVersion(ctx, admin.ID)
	if err != nil {
		return nil, err
	}
	if replacement.TokenVersion < current {
		if _, err := s.tokenRepo.DeleteByToken(ctx, replacement.Token); err != nil {
			return nil, fmt.Errorf("failed to delete revoked successor: %w", err)
		}
		return nil, fmt.Errorf("session revoked: %w", ErrTokenRejected)
	}

	weddingID, err := s.activeWeddingScope(ctx, admin.ID, replacement.WeddingID)
	if err != nil {
		return nil, err
	}
	accessToken, err := s.signAccessToken(admin, weddingID, current)
	if err != nil {
		return nil, err
	}
	return s.sessionResult(ctx, admin, accessToken, replacement.Token)
}

// activeWeddingScope returns weddingID only while the user still has access to
// that wedding; a revoked grant degrades the session to unscoped.
func (s *AuthService) activeWeddingScope(ctx context.Context, userID uuid.UUID, weddingID *uuid.UUID) (*uuid.UUID, error) {
	if weddingID == nil {
		return nil, nil
	}
	ok, err := s.adminRepo.HasWeddingAccess(ctx, userID, *weddingID)
	if err != nil {
		return nil, fmt.Errorf("failed to check wedding access: %w", err)
	}
	if !ok {
		return nil, nil
	}
	return weddingID, nil
}

// CheckAuthRate caps every auth endpoint (login/refresh/register) at 25
// requests per second per client IP. It fails open: a Redis outage must not
// lock users out, and sustained abuse through an outage is itself visible.
func (s *AuthService) CheckAuthRate(ctx context.Context, ip string) error {
	key := fmt.Sprintf("auth:ip:%s:%d", ip, time.Now().Unix())
	return s.rateLimit(ctx, key, 25, time.Second)
}

// CheckLoginAccountRate locks one account after 25 failed logins per 15 min,
// scaled to the 25/s per-IP allowance. It reserves a slot before the password
// check, so parallel guesses cannot all pass; ReleaseLoginAccount returns it.
func (s *AuthService) CheckLoginAccountRate(ctx context.Context, email, ip string) error {
	return s.reserveAttempt(ctx, loginFailKey(email, ip), 25, 15*time.Minute)
}

// ReleaseLoginAccount returns the slot CheckLoginAccountRate reserved, for any
// outcome other than a wrong password.
func (s *AuthService) ReleaseLoginAccount(ctx context.Context, email, ip string) {
	s.releaseAttempt(ctx, loginFailKey(email, ip))
}

// loginFailKey scopes lockout to email+IP so an attacker cannot lock a victim out from elsewhere.
func loginFailKey(email, ip string) string {
	return "login:acct:" + strings.ToLower(strings.TrimSpace(email)) + ":" + ip
}

// CheckCredentialIPRate caps register attempts at 10 per minute per IP; every
// attempt counts. Its own key keeps registrations from locking staff logins
// that share a venue NAT out of the login cap.
func (s *AuthService) CheckCredentialIPRate(ctx context.Context, ip string) error {
	return s.rateLimit(ctx, "reg:ip:"+ip, 10, time.Minute)
}

// CheckLoginIPRate blocks an IP after 10 failed credential attempts per minute.
// It only reads the count, so logins in flight hold no slot and staff sharing
// venue Wi-Fi can all sign in at once. Parallel guesses can overshoot this
// coarse NAT-wide cap; the per-account reservation is the strict limit.
// It fails open like rateLimit.
func (s *AuthService) CheckLoginIPRate(ctx context.Context, ip string) error {
	n, err := s.redisClient.Get(ctx, "ratelimit:cred:ip:"+ip).Int64()
	if err != nil && !errors.Is(err, redis.Nil) {
		slog.Warn("rate limit unavailable, failing open", "key", "cred:ip:"+ip, "err", err)
		return nil
	}
	if n >= 10 {
		return errTooManyAttempts
	}
	return nil
}

// RecordLoginIPFailure counts one wrong password against the IP's login cap.
func (s *AuthService) RecordLoginIPFailure(ctx context.Context, ip string) {
	// WithoutCancel: a client that hangs up after a wrong password must still be counted, or it sprays accounts uncapped.
	if _, err := s.incrWindow(context.WithoutCancel(ctx), "cred:ip:"+ip, time.Minute); err != nil {
		slog.Warn("record login failure unavailable", "key", "cred:ip:"+ip, "err", err)
	}
}

// CheckPublicRate caps public kiosk endpoints at 200 req/s per client IP. Many
// guest phones share one venue NAT, and one kiosk load is about 5 requests.
func (s *AuthService) CheckPublicRate(ctx context.Context, ip string) error {
	key := fmt.Sprintf("public:ip:%s:%d", ip, time.Now().Unix())
	return s.rateLimit(ctx, key, 200, time.Second)
}

// CheckUploadRate caps uploads at 60 per hour per account; files are kept forever.
func (s *AuthService) CheckUploadRate(ctx context.Context, userID uuid.UUID) error {
	return s.rateLimit(ctx, "upload:user:"+userID.String(), 60, time.Hour)
}

// incrWindow atomically bumps key and sets its TTL on first hit (MULTI/EXEC),
// so a key can never be left without expiry.
func (s *AuthService) incrWindow(ctx context.Context, key string, window time.Duration) (int64, error) {
	var incr *redis.IntCmd
	_, err := s.redisClient.TxPipelined(ctx, func(p redis.Pipeliner) error {
		incr = p.Incr(ctx, "ratelimit:"+key)
		p.ExpireNX(ctx, "ratelimit:"+key, window)
		return nil
	})
	if err != nil {
		return 0, err
	}
	return incr.Val(), nil
}

func (s *AuthService) rateLimit(ctx context.Context, key string, limit int64, window time.Duration) error {
	n, err := s.incrWindow(ctx, key, window)
	if err != nil {
		slog.Warn("rate limit unavailable, failing open", "key", key, "err", err)
		return nil
	}
	if n > limit {
		return errors.New("too many requests, slow down")
	}
	return nil
}

// reserveAttempt counts an attempt up front (atomic INCR), so concurrent
// requests cannot all read the old count. It fails open like rateLimit.
func (s *AuthService) reserveAttempt(ctx context.Context, key string, limit int64, window time.Duration) error {
	n, err := s.incrWindow(ctx, key, window)
	if err != nil {
		slog.Warn("rate limit unavailable, failing open", "key", key, "err", err)
		return nil
	}
	if n > limit {
		return errTooManyAttempts
	}
	return nil
}

// releaseScript decrements only a live key: DECR on an expired key would
// create a negative counter with no TTL.
var releaseScript = redis.NewScript(`if redis.call('EXISTS', KEYS[1]) == 1 then return redis.call('DECR', KEYS[1]) end return 0`)

func (s *AuthService) releaseAttempt(ctx context.Context, key string) {
	// WithoutCancel: a client disconnect must not skip the release and keep the slot like a wrong password.
	if err := releaseScript.Run(context.WithoutCancel(ctx), s.redisClient, []string{"ratelimit:" + key}).Err(); err != nil {
		slog.Warn("release rate limit slot failed", "key", key, "err", err)
	}
}

// Logout deletes the refresh token and blacklists the access token's JTI.
// Blacklisting is best-effort: a Redis failure does not prevent refresh token deletion.
func (s *AuthService) Logout(ctx context.Context, refreshToken string, accessToken string) error {
	// Blacklist the access token JTI (best-effort — don't block logout on Redis failure)
	if accessToken != "" {
		if claims, err := s.parseTokenClaims(accessToken); err == nil && claims != nil {
			if err := s.BlacklistAccessToken(ctx, claims); err != nil {
				slog.Warn("blacklist access token at logout failed", "user", claims.Subject, "err", err)
			}
		}
	}
	// Postgres rejects a NUL byte or invalid UTF-8 with SQLSTATE 22021, which
	// would read as an outage instead of a bad token. There is nothing to delete:
	// logout of an unknown token is not an error.
	if !validText(refreshToken) {
		return nil
	}
	// Logging out with an already-consumed token is not an error, but the
	// successor it was rotated into must die with it.
	return s.tokenRepo.DeleteChain(ctx, refreshToken)
}

// ValidateToken parses and validates a JWT, then checks blacklist and token version.
func (s *AuthService) ValidateToken(ctx context.Context, tokenStr string) (*AccessClaims, error) {
	token, err := jwt.ParseWithClaims(tokenStr, &AccessClaims{}, func(t *jwt.Token) (interface{}, error) {
		// Only HS256 is accepted: the type assertion alone also admits HS384/HS512.
		if t.Method != jwt.SigningMethodHS256 {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return s.secret, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTokenRejected, err)
	}
	claims, ok := token.Claims.(*AccessClaims)
	if !ok || !token.Valid {
		return nil, ErrTokenRejected
	}

	// Enforce required claims
	if claims.AdminID == uuid.Nil || claims.Role == "" || claims.ID == "" || claims.ExpiresAt == nil {
		return nil, fmt.Errorf("token missing required claim: %w", ErrTokenRejected)
	}

	// Check blacklist (targeted, time-bounded check — do this first)
	blacklisted, err := s.IsTokenBlacklisted(ctx, claims.ID)
	if err != nil {
		// Fail-closed: Redis error = reject
		return nil, fmt.Errorf("service temporarily unavailable: %w", err)
	}
	if blacklisted {
		return nil, fmt.Errorf("token has been revoked: %w", ErrTokenRejected)
	}

	// Check token version (broader sweep)
	storedTV, err := s.GetTokenVersion(ctx, claims.AdminID)
	if errors.Is(err, ErrTokenRejected) {
		return nil, err
	}
	if err != nil {
		// Fail-closed: Redis error = reject
		return nil, fmt.Errorf("service temporarily unavailable: %w", err)
	}
	if claims.TokenVersion < storedTV {
		return nil, fmt.Errorf("token version is stale: %w", ErrTokenRejected)
	}

	// Redis is a cache that can be restored from a snapshot older than a revoke;
	// the durable primary-key read is deliberate so a restored snapshot cannot revive a revoked token.
	// No repo only in Redis-only unit tests; production always wires one.
	if s.adminRepo != nil {
		durableTV, err := s.adminRepo.TokenVersion(ctx, claims.AdminID)
		if err != nil {
			return nil, lookupErr("load durable token version", err)
		}
		if claims.TokenVersion < durableTV {
			return nil, fmt.Errorf("token version is stale in database: %w", ErrTokenRejected)
		}
	}

	return claims, nil
}

// BlacklistAccessToken adds the JTI to the Redis blacklist with TTL = remaining token life.
func (s *AuthService) BlacklistAccessToken(ctx context.Context, claims *AccessClaims) error {
	if claims.ExpiresAt == nil || claims.ID == "" {
		return errors.New("cannot blacklist token: missing expiration or JTI")
	}
	ttl := time.Until(claims.ExpiresAt.Time)
	if ttl <= 0 {
		// Token already expired, no need to blacklist
		return nil
	}
	key := fmt.Sprintf("blacklist:jti:%s", claims.ID)
	return s.redisClient.Set(ctx, key, "1", ttl).Err()
}

// IsTokenBlacklisted checks if a JTI is in the Redis blacklist.
func (s *AuthService) IsTokenBlacklisted(ctx context.Context, jti string) (bool, error) {
	key := fmt.Sprintf("blacklist:jti:%s", jti)
	exists, err := s.redisClient.Exists(ctx, key).Result()
	if err != nil {
		return false, err
	}
	return exists > 0, nil
}

// GetTokenVersion returns the current token version for a user. Redis is the
// cache; a missing key (never revoked, or Redis lost its data) is reloaded from
// Postgres so revoked tokens stay dead across a Redis restart.
func (s *AuthService) GetTokenVersion(ctx context.Context, userID uuid.UUID) (int, error) {
	key := fmt.Sprintf("user:%s:tv", userID.String())
	val, err := s.redisClient.Get(ctx, key).Int()
	// No repo only in Redis-only unit tests; production always wires one.
	if !errors.Is(err, redis.Nil) {
		return val, err
	}
	if s.adminRepo == nil {
		return 0, nil
	}
	stored, err := s.adminRepo.TokenVersion(ctx, userID)
	if err != nil {
		return 0, lookupErr("load token version", err)
	}
	// SETNX: a revoke that INCRed meanwhile keeps its higher value.
	if err := s.redisClient.SetNX(ctx, key, stored, 0).Err(); err != nil {
		return 0, err
	}
	return s.redisClient.Get(ctx, key).Int()
}

// mintTokenVersion returns the version to stamp on a newly minted token: the
// larger of the cached version and the durable copy, raised through Redis so a
// snapshot older than Postgres cannot mint tokens the database already rejects.
// Only the raise is limited to mint paths: ValidateToken reads the cache plus its
// own durable primary-key check and never writes the key.
func (s *AuthService) mintTokenVersion(ctx context.Context, userID uuid.UUID) (int, error) {
	if s.adminRepo == nil {
		return s.GetTokenVersion(ctx, userID)
	}
	stored, err := s.adminRepo.TokenVersion(ctx, userID)
	if err != nil {
		return 0, lookupErr("load token version", err)
	}
	key := fmt.Sprintf("user:%s:tv", userID.String())
	return raiseTVScript.Run(ctx, s.redisClient, []string{key}, stored).Int()
}

// raiseTVScript sets KEYS[1] to ARGV[1] unless it already holds more, so a
// concurrent INCR is never lowered. Returns the resulting value.
var raiseTVScript = redis.NewScript(`local cur = tonumber(redis.call('GET', KEYS[1]) or '0') local want = tonumber(ARGV[1]) if cur < want then redis.call('SET', KEYS[1], want) return want end return cur`)

// RevokeUserTokens bumps the token version in Redis and deletes all refresh tokens for the user.
// Delete first, then INCR — closes the TOCTOU race where an attacker refreshes between INCR and delete.
func (s *AuthService) RevokeUserTokens(ctx context.Context, userID uuid.UUID) error {
	// Step 1: Delete refresh tokens from Postgres first.
	// Any concurrent Refresh call after this point will fail at FindByToken.
	if err := s.tokenRepo.DeleteByAdminID(ctx, userID); err != nil {
		return fmt.Errorf("failed to delete refresh tokens: %w", err)
	}
	// Step 2: Bump token version. Any existing access token with old tv is now rejected by middleware.
	// Retry on transient Redis failures — can't undo the Postgres delete.
	key := fmt.Sprintf("user:%s:tv", userID.String())
	var lastErr error
	var tv int64
	for range 3 {
		// Load the durable value first, so INCR on an emptied Redis cannot
		// start below versions already revoked.
		_, lastErr = s.GetTokenVersion(ctx, userID)
		if errors.Is(lastErr, ErrTokenRejected) {
			// Account row is gone: its tokens already fail validation and its
			// refresh tokens were deleted above.
			return nil
		}
		if lastErr != nil {
			continue
		}
		if tv, lastErr = s.redisClient.Incr(ctx, key).Result(); lastErr == nil {
			break
		}
	}
	if lastErr != nil {
		return fmt.Errorf("failed to increment token version after retries: %w", lastErr)
	}
	// Redis restored from an old snapshot can sit below Postgres; go above the
	// durable version so tokens minted at it are revoked too.
	stored, err := s.adminRepo.TokenVersion(ctx, userID)
	if err != nil {
		if err = lookupErr("load token version", err); errors.Is(err, ErrTokenRejected) {
			return nil
		}
		return err
	}
	if int64(stored) >= tv {
		if tv, err = raiseTVScript.Run(ctx, s.redisClient, []string{key}, stored+1).Int64(); err != nil {
			return fmt.Errorf("failed to raise token version: %w", err)
		}
	}
	if err := s.adminRepo.RaiseTokenVersion(ctx, userID, int(tv)); err != nil {
		return fmt.Errorf("failed to persist token version: %w", err)
	}
	// A Rotate that committed between the first delete and the INCR leaves a
	// successor row behind; delete again now that refresh can no longer mint
	// under the old version.
	if err := s.tokenRepo.DeleteByAdminID(ctx, userID); err != nil {
		return fmt.Errorf("failed to delete refresh tokens after bump: %w", err)
	}
	return nil
}

// discardIfRevoked rejects successor refresh token minted under a version a
// revoke has since superseded: the Rotate committed after the bump, so the row
// outlived the session. Remove it and reject instead of handing it out.
func (s *AuthService) discardIfRevoked(ctx context.Context, userID uuid.UUID, refreshToken string, mintedVersion int) error {
	current, err := s.GetTokenVersion(ctx, userID)
	if err != nil {
		return fmt.Errorf("failed to read token version: %w", err)
	}
	if mintedVersion >= current {
		return nil
	}
	if _, err := s.tokenRepo.DeleteByToken(ctx, refreshToken); err != nil {
		return fmt.Errorf("failed to delete revoked successor: %w", err)
	}
	return fmt.Errorf("session revoked: %w", ErrTokenRejected)
}

// lookupErr maps a missing row to ErrTokenRejected and keeps any other error
// as an outage, so a database failure never reads as a bad token.
func lookupErr(what string, err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return fmt.Errorf("%s: %w", what, ErrTokenRejected)
	}
	return fmt.Errorf("%s: %w", what, err)
}

// parseTokenClaims parses a JWT without blacklist/tv checks — used only for extracting claims during logout.
func (s *AuthService) parseTokenClaims(tokenStr string) (*AccessClaims, error) {
	token, err := jwt.ParseWithClaims(tokenStr, &AccessClaims{}, func(t *jwt.Token) (interface{}, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return s.secret, nil
	}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}))
	if err != nil {
		return nil, err
	}
	claims, ok := token.Claims.(*AccessClaims)
	if !ok || !token.Valid {
		return nil, errors.New("invalid token")
	}
	return claims, nil
}

// signAccessToken mints a JWT for an already-resolved token version, so callers
// that read the version up front cannot mint under a newer one.
func (s *AuthService) signAccessToken(admin *models.AdminUser, weddingID *uuid.UUID, tv int) (string, error) {
	now := time.Now()
	expiry := now.Add(15 * time.Minute)
	claims := AccessClaims{
		AdminID:             admin.ID,
		WeddingID:           weddingID,
		Role:                admin.Role,
		TokenVersion:        tv,
		ForcePasswordChange: admin.ForcePasswordChange,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.New().String(),
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expiry),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(s.secret)
}

// buildRefreshToken returns an unsaved refresh token row stamped with the
// version it was minted under.
func (s *AuthService) buildRefreshToken(adminID uuid.UUID, weddingID *uuid.UUID, tv int) (*models.RefreshToken, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return &models.RefreshToken{
		ID:           uuid.New(),
		AdminID:      adminID,
		TokenVersion: tv,
		WeddingID:    weddingID,
		Token:        hex.EncodeToString(b),
		ExpiresAt:    time.Now().Add(7 * 24 * time.Hour),
	}, nil
}
