package blupay

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"
)

var timestampPattern = regexp.MustCompile("^[0-9]{10,16}$")
var signaturePattern = regexp.MustCompile("^[a-f0-9]{64}$")

type WebhookHeaders struct {
	Timestamp string
	Signature string
	EventID   string
}

type Event struct {
	ID   string          `json:"event_id"`
	Type string          `json:"event_type"`
	Data json.RawMessage `json:"data"`
}

// VerifyWebhook authenticates raw request bytes and returns the event for durable deduplication.
func VerifyWebhook(raw []byte, headers WebhookHeaders, secret string, now time.Time) (Event, error) {
	var event Event
	sent, err := strconv.ParseInt(headers.Timestamp, 10, 64)
	if secret == "" || headers.EventID == "" || len(headers.EventID) > 255 ||
		err != nil || !timestampPattern.MatchString(headers.Timestamp) ||
		!signaturePattern.MatchString(headers.Signature) ||
		sent < now.UnixMilli()-300_000 || sent > now.UnixMilli()+300_000 {
		return event, errors.New("invalid or stale BluPay webhook")
	}
	digest := hmac.New(sha256.New, []byte(secret))
	digest.Write([]byte(headers.Timestamp))
	digest.Write(raw)
	signature, _ := hex.DecodeString(headers.Signature)
	if !hmac.Equal(signature, digest.Sum(nil)) {
		return event, errors.New("invalid BluPay webhook signature")
	}
	if !utf8.Valid(raw) || json.Unmarshal(raw, &event) != nil ||
		event.ID != headers.EventID || event.Type == "" {
		return Event{}, errors.New("invalid BluPay webhook event")
	}
	return event, nil
}
