package httpapi

import (
	"context"
	"net/http"
	"time"
)

func timeoutForResourceTransfers(standard, resourceTransfer time.Duration) func(http.Handler) http.Handler {
	if standard <= 0 {
		standard = 30 * time.Second
	}
	if resourceTransfer < standard {
		resourceTransfer = standard
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			timeout := standard
			if isResourceUploadRequest(r) || (r.Method == http.MethodGet && r.URL.Path == "/api/v1/resources/download") {
				timeout = resourceTransfer
			}
			ctx, cancel := context.WithTimeout(r.Context(), timeout)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
