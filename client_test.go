package blupay

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"
)

func TestPaymentHTTPContract(t *testing.T) {
	const link = "AbCd1234_-xy"
	const root = "/api/v1/invoices/"
	type recorded struct {
		Method, Path, Key, Token, Body string
	}
	log := make(chan recorded, 10)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		log <- recorded{r.Method, r.URL.Path, r.Header.Get("Idempotency-Key"), r.Header.Get("X-API-Key"), string(raw)}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "contract-test")
		if r.URL.Path == root+link+"/checkout/select-currency/" {
			w.WriteHeader(http.StatusConflict)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"error": false, "number": 0, "message": map[string]any{
			"link": link, "paymentUrl": "https://blupay.me/pay/" + link, "status": "Paid", "receivedCurrencyAmount": "0.02",
		}})
	}))
	defer server.Close()
	client, err := New("sandbox-fixture", Options{BaseURL: server.URL + "/api"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	body := InvoiceInput{CurrencyAmount: "0.01000001", CurrencySymbol: "USD"}
	for range 2 {
		invoice, err := client.CreateInvoice(ctx, body, "persisted-key")
		if err != nil || invoice.Link != link {
			t.Fatalf("create: %v %v", invoice, err)
		}
	}
	if invoice, err := client.GetInvoice(ctx, link); err != nil || invoice.Status != "Paid" {
		t.Fatalf("status: %v %v", invoice, err)
	}
	var apiErr *APIError
	if _, err := client.SelectCurrency(ctx, link, 3); !errors.As(err, &apiErr) ||
		apiErr.Status != 409 || apiErr.RequestID != "contract-test" {
		t.Fatalf("selection error: %v", err)
	}
	if _, err := client.GetCheckout(ctx, link); err != nil {
		t.Fatal(err)
	}
	if _, err := client.GetReceipt(ctx, link); err != nil {
		t.Fatal(err)
	}
	want := []string{"POST " + root, "POST " + root, "GET " + root + link + "/",
		"POST " + root + link + "/checkout/select-currency/", "GET " + root + link + "/checkout/", "GET " + root + link + "/received/"}
	got := []string{}
	close(log)
	priorBody := ""
	for row := range log {
		got = append(got, row.Method+" "+row.Path)
		if row.Token != "sandbox-fixture" {
			t.Fatal("missing authentication")
		}
		if row.Path == root {
			if row.Key != "persisted-key" || (priorBody != "" && priorBody != row.Body) {
				t.Fatal("inconsistent idempotency replay")
			}
			priorBody = row.Body
		}
		if row.Path == root+link+"/checkout/select-currency/" && (row.Body != `{"currencyNetworkId":3}` || row.Key != "") {
			t.Fatal("incorrect selection payload")
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("requests = %v", got)
	}
}

func TestVerifyWebhook(t *testing.T) {
	body := []byte(`{"event_id":"evt_fixture","event_type":"invoice.paid"}`)
	headers := WebhookHeaders{Timestamp: "1795770000000", EventID: "evt_fixture"}
	mac := hmac.New(sha256.New, []byte("fixture"))
	mac.Write([]byte(headers.Timestamp))
	mac.Write(body)
	headers.Signature = hex.EncodeToString(mac.Sum(nil))
	now := time.UnixMilli(1795770000000)
	event, err := VerifyWebhook(body, headers, "fixture", now)
	if err != nil || event.Type != "invoice.paid" {
		t.Fatalf("event = %v, err = %v", event, err)
	}
	if _, err := VerifyWebhook(append(body, ' '), headers, "fixture", now); err == nil {
		t.Fatal("accepted altered bytes")
	}
	if _, err := VerifyWebhook(body, headers, "fixture", now.Add(301*time.Second)); err == nil {
		t.Fatal("accepted stale event")
	}
}
