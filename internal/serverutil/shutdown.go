package serverutil

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// Shutdown gracefully stops server before the timeout and force-closes it on failure.
func Shutdown(server *http.Server, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		if closeErr := server.Close(); closeErr != nil {
			return errors.Join(err, closeErr)
		}
		return err
	}
	return nil
}
