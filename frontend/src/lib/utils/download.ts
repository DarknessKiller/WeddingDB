// Saves a blob under a filename. The anchor is in the document so the click
// counts, and the URL is revoked after a delay: revoking at once cancels the
// download in Firefox and Safari.
export function downloadBlob(blob: Blob, filename: string): void {
	const url = URL.createObjectURL(blob);
	const a = document.createElement('a');
	a.href = url;
	a.download = filename;
	document.body.appendChild(a);
	a.click();
	a.remove();
	setTimeout(() => URL.revokeObjectURL(url), 1000);
}
