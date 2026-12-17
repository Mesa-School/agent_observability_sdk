package bootstrap

import (
	"crypto/sha256"
	"crypto/subtle"
	"net/http"

	"go.laravel.com/web"
)

// password asks every visitor for one shared password, with HTTP Basic
// authentication: the browser shows its own sign-in box, then sends the
// password again with each call the page makes. Any user name will do.
type password struct{ want [sha256.Size]byte }

func newPassword(text string) password { return password{want: sha256.Sum256([]byte(text))} }

// Handle refuses a request without the password.
func (p password) Handle(r *web.Request, next web.Next) *web.Response {
	_, given, _ := r.BasicAuth()
	got := sha256.Sum256([]byte(given)) // as long as the password, so the comparison takes the same time for any guess
	if subtle.ConstantTimeCompare(got[:], p.want[:]) == 1 {
		return next(r)
	}
	return web.Text("This chatbot asks for a password.\n").WithStatus(http.StatusUnauthorized).
		WithHeader("WWW-Authenticate", `Basic realm="llmtrace", charset="UTF-8"`)
}
