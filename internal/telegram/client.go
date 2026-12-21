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

type BotAPI interface {
	Messenger
	SendTextWithToken(ctx context.Context, token string, chatID int64, text string) error
	GetMe(ctx context.Context, token string) (string, error)
	SetWebhook(ctx context.Context, token, webhookURL, secretToken string) error
	GetWebhookInfo(ctx context.Context, token string) (WebhookInfo, error)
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

type setWebhookRequest struct {
	URL         string `json:"url"`
	SecretToken string `json:"secret_token,omitempty"`
}

type apiResponse struct {
	OK          bool            `json:"ok"`
	Description string          `json:"description,omitempty"`
	Result      json.RawMessage `json:"result,omitempty"`
}

type getMeResult struct {
	Username string `json:"username"`
}

func (c *Client) SendText(ctx context.Context, chatID int64, text string) error {
	return c.SendTextWithToken(ctx, c.token, chatID, text)
}

func (c *Client) SendTextWithToken(ctx context.Context, token string, chatID int64, text string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	token = strings.TrimSpace(token)
	if token == "" || chatID == 0 {
		return fmt.Errorf("telegram: bot token and recipient chat are required")
	}
	var res apiResponse
	return c.postJSON(ctx, token, "sendMessage", sendMessageRequest{ChatID: chatID, Text: text}, &res)
}

func (c *Client) GetMe(ctx context.Context, token string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return "", fmt.Errorf("telegram: bot token is required")
	}
	var res apiResponse
	if err := c.postJSON(ctx, token, "getMe", struct{}{}, &res); err != nil {
		return "", err
	}
	var me getMeResult
	if len(res.Result) > 0 {
		_ = json.Unmarshal(res.Result, &me)
	}
	if me.Username == "" {
		return "", nil
	}
	return "@" + strings.TrimPrefix(me.Username, "@"), nil
}

func (c *Client) SetWebhook(ctx context.Context, token, webhookURL, secretToken string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return fmt.Errorf("telegram: bot token is required")
	}
	webhookURL = strings.TrimSpace(webhookURL)
	if webhookURL == "" {
		return fmt.Errorf("telegram: webhook URL is required")
	}
	var res apiResponse
	return c.postJSON(ctx, token, "setWebhook", setWebhookRequest{
		URL:         webhookURL,
		SecretToken: strings.TrimSpace(secretToken),
	}, &res)
}

func (c *Client) GetWebhookInfo(ctx context.Context, token string) (WebhookInfo, error) {
	if err := ctx.Err(); err != nil {
		return WebhookInfo{}, err
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return WebhookInfo{}, fmt.Errorf("telegram: bot token is required")
	}
	var res apiResponse
	if err := c.postJSON(ctx, token, "getWebhookInfo", struct{}{}, &res); err != nil {
		return WebhookInfo{}, err
	}
	var info WebhookInfo
	if len(res.Result) > 0 {
		if err := json.Unmarshal(res.Result, &info); err != nil {
			return WebhookInfo{}, fmt.Errorf("telegram: invalid getWebhookInfo response")
		}
	}
	return info, nil
}

func (c *Client) postJSON(ctx context.Context, token, method string, payload any, out *apiResponse) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("telegram: encode request failed")
	}
	endpoint := "https://api.telegram.org/bot" + token + "/" + method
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

	if err := json.NewDecoder(io.LimitReader(resp.Body, 32<<10)).Decode(out); err != nil {
		return fmt.Errorf("telegram: invalid API response")
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices || !out.OK {
		if out.Description != "" {
			return fmt.Errorf("telegram: %s (status %d)", out.Description, resp.StatusCode)
		}
		return fmt.Errorf("telegram: API returned status %d", resp.StatusCode)
	}
	return nil
}
