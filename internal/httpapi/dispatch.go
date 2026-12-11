package httpapi

import "net/http"

// RouteGroup handles an API request if it owns the route, returning true even
// when the response is an error. Returning false must leave the writer untouched
// so that later route groups can attempt to handle the request.
type RouteGroup func(http.ResponseWriter, *http.Request) bool

// Dispatch evaluates groups in registration order and stops at the first match.
// In particular, specific recording routes must precede generic ID routes.
// Method mismatches are left to the caller's not-found policy.
func Dispatch(w http.ResponseWriter, r *http.Request, groups ...RouteGroup) bool {
	for _, group := range groups {
		if group != nil && group(w, r) {
			return true
		}
	}
	return false
}
