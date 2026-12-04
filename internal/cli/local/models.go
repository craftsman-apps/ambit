package local

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ListModels reads GET <llmURL>/v1/models with the key: the IDs of the models that the key may use, in the order the
// gateway gives. It waits like CallWith while the gateway settles (a key made a moment ago answers 403 first), for at
// most limit; an answer without a model is an error, because a tool cannot be set up with an empty list.
func ListModels(ctx context.Context, c *http.Client, llmURL, key string, limit, every time.Duration) ([]string, error) {
	deadline := time.Now().Add(limit)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	last, lastStatus := "", 0
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, llmURL+"/v1/models", nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := c.Do(req)
		if err == nil {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			resp.Body.Close()
			switch {
			case resp.StatusCode == http.StatusOK:
				return modelIDs(b)
			case settling[resp.StatusCode]:
				last, lastStatus = fmt.Sprintf("HTTP %d: %.200s", resp.StatusCode, strings.TrimSpace(string(b))), resp.StatusCode
			default:
				return nil, &ProviderError{Status: resp.StatusCode, Body: fmt.Sprintf("%.300s", strings.TrimSpace(string(b)))}
			}
		} else if ctx.Err() == nil {
			last, lastStatus = err.Error(), 0
		}
		if last == "" {
			last = "no answer: the request was still waiting when the time ran out"
		}
		if time.Now().After(deadline) {
			return nil, &NoAnswerError{Limit: limit, LastStatus: lastStatus, Last: last}
		}
		select {
		case <-ctx.Done():
			return nil, &NoAnswerError{Limit: limit, LastStatus: lastStatus, Last: last}
		case <-time.After(every):
		}
	}
}

// modelIDs reads {"data":[{"id":"..."}]}, the OpenAI list the gateway answers.
func modelIDs(b []byte) ([]string, error) {
	var l struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("the model list is not JSON: %.200s", b)
	}
	var ids []string
	for _, m := range l.Data {
		if m.ID != "" {
			ids = append(ids, m.ID)
		}
	}
	if len(ids) == 0 {
		return nil, fmt.Errorf("the gateway lists no model for this key")
	}
	return ids, nil
}
