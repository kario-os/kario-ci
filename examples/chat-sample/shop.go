package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/kario-os/kario/examples/chat-sample/bot"
	"github.com/kario-os/kario/pay"
	"github.com/kario-os/kario/sdk"
	"github.com/kario-os/kario/ui"
)

// The shop: the demo merchant's page, a coffee shop whose server is the
// chat server. Its server makes each order and signs it (POST /v1/orders,
// cmd/phone-chatsrv), the app hands the order string to the system
// (sdk.App.RequestPayment), which hands it to the default payment app, and
// the page says how it went: what a merchant's app hears, a hint its
// server confirms with the provider.

func (c *chat) shopScreen() ui.Screen {
	s := ui.Screen{ID: "shop", Title: bot.ShopName, Body: []ui.Node{
		sdk.Styled(ui.StyleDim, tr.T("A merchant demo: the chat server makes and signs the order; the payment app checks the signature, and you confirm there")),
	}}
	for _, it := range bot.Menu {
		s.Body = append(s.Body, ui.Node{Kind: ui.KindItem, ID: "buy:" + it.ID, Title: it.Name, Trailing: yuan(it.Price),
			Actions: []ui.Action{{ID: "buy", Label: tr.T("Order and pay"), Primary: true}}})
	}
	if c.shopSaid != "" {
		style := ui.StyleWarn
		if c.shopPaid {
			style = ui.StyleOK
		}
		s.Body = append(s.Body, sdk.Styled(style, c.shopSaid))
	}
	return s
}

func yuan(n int64) string { return fmt.Sprintf("¥%d.%02d", n/100, n%100) }

// buy orders item at the shop's server and pays the order it makes.
func (c *chat) buy(item string) {
	if c.srv == "" {
		c.app.Toast(tr.T("The shop needs the chat server"))
		return
	}
	if c.buying {
		return
	}
	c.buying = true
	raw, _ := json.Marshal(map[string]string{"app": c.app.ID, "item": item})
	client, url := c.http, c.srv+"/v1/orders"
	go func() {
		order, err := takeOrder(client, url, raw)
		c.app.Post(func() {
			if err != nil {
				c.buying = false
				c.app.Toast(tr.T("The shop cannot take the order: %v", err))
				return
			}
			c.app.RequestPayment(order, c.paid)
		})
	}()
}

// takeOrder is the order string the shop's server at url made for the
// order raw.
func takeOrder(client *http.Client, url string, raw []byte) (string, error) {
	resp, err := client.Post(url, "application/json", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, pay.MaxOrder+1024))
	if resp.StatusCode != http.StatusOK {
		return "", errors.New(strings.TrimSpace(string(body)))
	}
	var got struct {
		Order string `json:"order"`
	}
	if err := json.Unmarshal(body, &got); err != nil || got.Order == "" {
		return "", fmt.Errorf("not an order: %q", body)
	}
	return got.Order, nil
}

// paid is how the payment went, as the system says.
func (c *chat) paid(r pay.Result, err error) {
	c.buying = false
	c.shopPaid = err == nil && r.Status == pay.StatusPaid
	switch {
	case err != nil:
		c.shopSaid = tr.T("Not paid: %v", sdk.Reason(err))
	case c.shopPaid:
		c.shopSaid = tr.T("✓ Paid · order %s", r.OutTradeNo)
	case r.Status == pay.StatusCancelled:
		c.shopSaid = tr.T("Not paid: you cancelled order %s", r.OutTradeNo)
	default:
		c.shopSaid = tr.T("Not paid: order %s failed (%s)", r.OutTradeNo, r.Reason)
	}
	c.app.Update(c.shopScreen())
}
