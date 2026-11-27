package main

import (
	"context"
	"encoding/json"
	"log"
	"os"

	"github.com/blupay-dev/blupay-go"
)

func main() {
	if len(os.Args) != 5 {
		log.Fatal("usage: go run ./examples/invoice AMOUNT CURRENCY ORDER_ID SAVED_ATTEMPT_KEY")
	}
	client, err := blupay.New(os.Getenv("BLUPAY_API_KEY"), blupay.Options{})
	if err != nil {
		log.Fatal(err)
	}
	invoice, err := client.CreateInvoice(context.Background(), blupay.InvoiceInput{
		CurrencyAmount: os.Args[1], CurrencySymbol: os.Args[2], OrderID: os.Args[3],
	}, os.Args[4])
	if err != nil {
		log.Fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]string{"link": invoice.Link, "paymentUrl": invoice.PaymentURL}); err != nil {
		log.Fatal(err)
	}
}
