package telegram

import (
	"errors"
	"net/http"
)

type AppError struct {
	HTTPStatus int
	Code       string
	Title      string
}

func (e *AppError) Error() string {
	return e.Code + ": " + e.Title
}

var (
	ErrAccountUnavailable = &AppError{HTTPStatus: http.StatusNotFound, Code: "NOT_FOUND", Title: "Account not found."}
	ErrAlreadyLinked      = &AppError{HTTPStatus: http.StatusConflict, Code: "TELEGRAM_ALREADY_LINKED", Title: "This Telegram account is already linked to another WMP account."}
	ErrInvalidLink        = errors.New("Telegram link is invalid, expired, or already used")
)

type LinkStatus struct {
	Linked bool `json:"linked"`
}

type LinkResponse struct {
	LinkURL   string `json:"linkUrl"`
	ExpiresIn int    `json:"expiresInSeconds"`
}

type telegramUpdate struct {
	Message *telegramMessage `json:"message"`
}

type telegramMessage struct {
	From telegramUser `json:"from"`
	Chat telegramChat `json:"chat"`
	Text string       `json:"text"`
}

type telegramUser struct {
	ID int64 `json:"id"`
}

type telegramChat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}
