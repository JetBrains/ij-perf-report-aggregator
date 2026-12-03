package degradation_detector

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

func reportStateUrl(backendUrl, report string) string {
	return backendUrl + "/api/meta/detectorReportState?report=" + url.QueryEscape(report)
}

// FetchReportState reads what the previous run stored for the report into state, and reports whether there is one.
func FetchReportState(backendUrl string, client *http.Client, report string, state any) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reportStateUrl(backendUrl, report), http.NoBody)
	if err != nil {
		return false, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("failed to get the state of the report %s: %s", report, resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(state); err != nil {
		return false, fmt.Errorf("failed to decode the state of the report %s: %w", report, err)
	}
	return true, nil
}

// SaveReportState stores the state of the report for the next run.
func SaveReportState(backendUrl string, client *http.Client, report string, state any) error {
	body, err := json.Marshal(state)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, reportStateUrl(backendUrl, report), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("failed to store the state of the report %s: %s", report, resp.Status)
	}
	return nil
}
