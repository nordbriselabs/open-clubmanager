package httpguard

import "net/http"

// NoStore tells the client to keep no answer in a cache. Nearly all of them
// carry club data, and the webview could leave it unencrypted on disk, even
// after it was deleted in the app. It belongs in front of all other
// middlewares, so that answers they give themselves (refused requests, a
// panic) carry the header too.
func NoStore(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}
