package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/spf13/cobra"
)

// Probe the same entry point used by the reverse proxy. In gateway mode the
// module's own port is dynamic, and the gateway can outlive the module.
var healthcheckCmd = &cobra.Command{
	Use:           "healthcheck",
	Short:         "Verify the local PPanel API heartbeat",
	Args:          cobra.NoArgs,
	SilenceUsage:  true,
	SilenceErrors: true,
	RunE: func(cmd *cobra.Command, args []string) error {
		return checkHeartbeat(cmd.Context(), "http://127.0.0.1:8080")
	},
}

func checkHeartbeat(ctx context.Context, baseURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v1/common/heartbeat", nil)
	if err != nil {
		return err
	}
	client := &http.Client{
		Timeout: 3 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("PPanel heartbeat unavailable")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("PPanel heartbeat returned HTTP %d", resp.StatusCode)
	}

	// A gateway fallback page and API errors can both return HTTP 200.
	var result struct {
		Code int
		Data struct{ Status bool }
	}
	const maxBody = 4096
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(body) > maxBody || json.Unmarshal(body, &result) != nil || result.Code != 200 || !result.Data.Status {
		return errors.New("invalid PPanel heartbeat")
	}
	return nil
}
