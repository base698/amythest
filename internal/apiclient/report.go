package apiclient

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
)

func PublishReport(ctx context.Context, cfg Config, html []byte) (string, error) {
	c, err := strandClient(cfg)
	if err != nil {
		return "", err
	}
	session, err := c.ensureSession(ctx, false)
	if err != nil {
		return "", err
	}
	var response struct {
		ID string `json:"id"`
	}
	if err = c.doWithSession(ctx, http.MethodPost, "/kanban/api/reports", map[string][]byte{"html": html}, &response, session); err != nil {
		return "", err
	}
	if response.ID != fmt.Sprintf("%x", sha256.Sum256(html)) {
		return "", fmt.Errorf("server did not confirm this report")
	}
	return response.ID, nil
}
