package httpapi

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/zwpaper/convene/internal/service"
)

func formatETag(version int64) string {
	return fmt.Sprintf(`"v%d"`, version)
}

func parseIfMatch(r *http.Request) (*int64, error) {
	raw := strings.TrimSpace(r.Header.Get("If-Match"))
	if raw == "" {
		return nil, service.ErrPreconditionRequired
	}

	tag := strings.TrimPrefix(raw, "W/")
	tag = strings.TrimSpace(tag)
	if len(tag) >= 2 && tag[0] == '"' && tag[len(tag)-1] == '"' {
		tag = tag[1 : len(tag)-1]
	}

	if !strings.HasPrefix(tag, "v") && !strings.HasPrefix(tag, "V") {
		return nil, &service.ValidationError{Message: fmt.Sprintf("invalid If-Match header %q; expected \"v<version>\"", raw)}
	}
	verStr := tag[1:]
	if verStr == "" {
		return nil, &service.ValidationError{Message: fmt.Sprintf("invalid If-Match header %q; expected \"v<version>\"", raw)}
	}
	ver, err := strconv.ParseInt(verStr, 10, 64)
	if err != nil || ver <= 0 {
		return nil, &service.ValidationError{Message: fmt.Sprintf("invalid If-Match version %q", raw)}
	}
	return &ver, nil
}

func matchesIfNoneMatch(header string, version int64) bool {
	if strings.TrimSpace(header) == "" {
		return false
	}
	target := fmt.Sprintf("v%d", version)
	for _, part := range strings.Split(header, ",") {
		p := strings.TrimSpace(part)
		if p == "*" {
			return true
		}
		p = strings.TrimPrefix(p, "W/")
		p = strings.TrimSpace(p)
		if len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"' {
			p = p[1 : len(p)-1]
		}
		if p == target {
			return true
		}
	}
	return false
}
