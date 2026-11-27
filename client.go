// Package blupay provides a server-side client for the BluPay v1 payment API.
package blupay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const defaultURL = "https://blupay.me/api"
const maxResponse = 4 << 20

var headerPattern = regexp.MustCompile("^[!-~]{1,255}$")
var linkPattern = regexp.MustCompile("^[A-Za-z0-9_-]{12}$")

// APIError reports the HTTP status and request ID without including private response content.
type APIError struct {
	Status    int
	RequestID string
	Message   string
}

func (e *APIError) Error() string { return e.Message }

// Options controls the transport. Leave fields empty for production defaults.
type Options struct {
	BaseURL string
	Timeout time.Duration
}

type Client struct {
	key  string
	base string
	http *http.Client
}

func New(apiKey string, options Options) (*Client, error) {
	if !headerPattern.MatchString(apiKey) {
		return nil, errors.New("expected a non-empty ASCII API key")
	}
	if options.BaseURL == "" {
		options.BaseURL = defaultURL
	}
	base, err := url.Parse(options.BaseURL)
	if err != nil || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("invalid BluPay API base URL")
	}
	host := base.Hostname()
	loopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if base.Scheme != "https" && !(loopback && base.Scheme == "http") {
		return nil, errors.New("API base URL must use HTTPS (HTTP is allowed on loopback)")
	}
	if options.Timeout == 0 {
		options.Timeout = 10 * time.Second
	}
	if options.Timeout < time.Millisecond || options.Timeout > 120*time.Second {
		return nil, errors.New("timeout must be between 1 ms and 120 seconds")
	}
	return &Client{key: apiKey, base: strings.TrimRight(base.String(), "/"), http: &http.Client{
		Timeout: options.Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}, nil
}

// InvoiceInput carries decimal strings and optional invoice settings.
type InvoiceInput struct {
	CurrencyAmount             string `json:"currencyAmount"`
	CurrencySymbol             string `json:"currencySymbol"`
	OrderID                    string `json:"orderId,omitempty"`
	OrderDescription           string `json:"orderDescription,omitempty"`
	CustomerEmail              string `json:"customerEmail,omitempty"`
	RedirectURL                string `json:"redirectUrl,omitempty"`
	WebhookURL                 string `json:"webhookUrl,omitempty"`
	TimeForPayment             int    `json:"timeForPayment,omitempty"`
	AcceptedCurrencyNetworkIDs []int  `json:"acceptedCurrencyNetworkIds,omitempty"`
}

// Invoice contains fields used to correlate an order and decide whether it is paid.
type Invoice struct {
	Link           string `json:"link"`
	PaymentURL     string `json:"paymentUrl"`
	OrderID        string `json:"orderId"`
	CurrencyAmount string `json:"currencyAmount"`
	CurrencySymbol string `json:"currencySymbol"`
	Status         string `json:"status"`
	IsSandbox      bool   `json:"isSandbox"`
}

func (c *Client) CreateInvoice(ctx context.Context, input InvoiceInput, key string) (Invoice, error) {
	var out Invoice
	if input.CurrencyAmount == "" || !headerPattern.MatchString(key) {
		return out, errors.New("expected a decimal currencyAmount and an idempotency key")
	}
	err := c.request(ctx, http.MethodPost, "/v1/invoices/", input, key, &out)
	return out, err
}

func (c *Client) GetInvoice(ctx context.Context, link string) (Invoice, error) {
	var out Invoice
	err := c.forInvoice(ctx, http.MethodGet, link, "", nil, &out)
	return out, err
}

func (c *Client) GetReceipt(ctx context.Context, link string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.forInvoice(ctx, http.MethodGet, link, "received/", nil, &out)
	return out, err
}

func (c *Client) GetCheckout(ctx context.Context, link string) (json.RawMessage, error) {
	var out json.RawMessage
	err := c.forInvoice(ctx, http.MethodGet, link, "checkout/", nil, &out)
	return out, err
}

func (c *Client) SelectCurrency(ctx context.Context, link string, currencyNetworkID int) (json.RawMessage, error) {
	var out json.RawMessage
	if currencyNetworkID < 1 || currencyNetworkID > 2_147_483_647 {
		return out, errors.New("invalid currencyNetworkId")
	}
	err := c.forInvoice(ctx, http.MethodPost, link, "checkout/select-currency/",
		map[string]int{"currencyNetworkId": currencyNetworkID}, &out)
	return out, err
}

func (c *Client) forInvoice(ctx context.Context, method, link, suffix string, body, out any) error {
	if !linkPattern.MatchString(link) {
		return errors.New("invalid invoice link")
	}
	return c.request(ctx, method, "/v1/invoices/"+link+"/"+suffix, body, "", out)
}

func (c *Client) request(ctx context.Context, method, path string, body any, key string, out any) error {
	var source io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		source = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, source)
	if err != nil {
		return errors.New("could not create BluPay request")
	}
	req.Header.Set("X-API-Key", c.key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("BluPay request failed: %w", err)
	}
	defer resp.Body.Close()
	failure := func(message string) error {
		return &APIError{resp.StatusCode, resp.Header.Get("X-Request-Id"), message}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return failure(fmt.Sprintf("BluPay returned HTTP %d", resp.StatusCode))
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil || len(raw) > maxResponse {
		return failure("could not read bounded BluPay response")
	}
	var envelope struct {
		Error   *bool           `json:"error"`
		Number  *int            `json:"number"`
		Message json.RawMessage `json:"message"`
	}
	if json.Unmarshal(raw, &envelope) != nil || envelope.Error == nil || *envelope.Error ||
		envelope.Number == nil || *envelope.Number != 0 || envelope.Message == nil {
		return failure("invalid BluPay response envelope")
	}
	if json.Unmarshal(envelope.Message, out) != nil {
		return failure("unexpected format in BluPay response")
	}
	return nil
}
