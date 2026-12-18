package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const telegramRequestTimeout = 10 * time.Second

type Messenger interface {
	SendText(ctx context.Context, chatID int64, text string) error
}

type Client struct {
	token      string
	httpClient *http.Client
}

func NewClient(token string, client *http.Client) *Client {
	if client == nil {
		client = &http.Client{Timeout: telegramRequestTimeout}
	}
	return &Client{token: strings.TrimSpace(token), httpClient: client}
}

type sendMessageRequest struct {
	ChatID int64  `json:"chat_id"`
	Text   string `json:"text"`
}

type apiResponse struct {
	OK bool `json:"ok"`
}

func (c *Client) SendText(ctx context.Context, chatID int64, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.token == "" || chatID == 0 {
		return fmt.Errorf("telegram: bot token and recipient chat are required")
	}

	body, err := json.Marshal(sendMessageRequest{ChatID: chatID, Text: text})
	if err != nil {
		return fmt.Errorf("telegram: encode message failed")
	}
	endpoint := "https://api.telegram.org/bot" + c.token + "/sendMessage"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("telegram: build request failed")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("telegram: request failed")
	}
	defer resp.Body.Close()

	var result apiResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<10)).Decode(&result); err != nil {
		return fmt.Errorf("telegram: invalid API response")
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices || !result.OK {
		return fmt.Errorf("telegram: API returned status %d", resp.StatusCode)
	}
	return nil
}
