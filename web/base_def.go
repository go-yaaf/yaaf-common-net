package web

import (
	"fmt"
	"strings"

	"github.com/gin-gonic/gin"
)

// RestEntry represent a single HTTP REST call
type RestEntry struct {
	Path    string          // Rest method path
	Method  string          // HTTP method verb
	Handler gin.HandlerFunc // Handler function
	Skip    int             // Skip validation
	Role    int             // Role flags
}

// ID returns the unique ID of the REST entry
func (b *RestEntry) ID(base string) string {
	return fmt.Sprintf("%s %s", b.Method, joinRoutePath(base, b.Path))
}

func joinRoutePath(base, sub string) string {
	base = strings.TrimRight(base, "/")
	if base == "" && sub == "" {
		return "/"
	}
	if sub == "" {
		return base
	}
	if !strings.HasPrefix(sub, "/") {
		sub = "/" + sub
	}
	return base + sub
}

// RestEndpoint is a group of RestEntry
type RestEndpoint interface {
	Path() string             // Rest method path
	RestEntries() []RestEntry // List of REST entries
}
