package webadmin

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/klppl/nubbe/adminapi"
)

func TestMapServiceError(t *testing.T) {
	tests := []struct {
		err        error
		wantStatus int
	}{
		{adminapi.ErrUnauthorized, http.StatusUnauthorized},
		{adminapi.ErrForbidden, http.StatusForbidden},
		{adminapi.ErrNotFound, http.StatusNotFound},
		{adminapi.ErrInvalid, http.StatusBadRequest},
		{fmt.Errorf("wrapped: %w", adminapi.ErrNotImplemented), http.StatusNotImplemented},
		{adminapi.ErrNotImplemented, http.StatusNotImplemented},
	}
	for _, tc := range tests {
		status, msg := mapServiceError(tc.err)
		if status != tc.wantStatus || msg == "" {
			t.Errorf("mapServiceError(%v) = (%d, %q), want status %d and non-empty message", tc.err, status, msg, tc.wantStatus)
		}
	}
}
