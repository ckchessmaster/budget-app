package privacy

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCeilWholeDollarCents(t *testing.T) {
	cases := []struct {
		in   int64
		want int64
	}{
		{-500, 0},
		{0, 0},
		{1, 100},
		{99, 100},
		{100, 100},
		{4701, 4800},
		{4785, 4800},
		{12345, 12400},
	}
	for _, tc := range cases {
		if got := CeilWholeDollarCents(tc.in); got != tc.want {
			t.Errorf("CeilWholeDollarCents(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestClientUpdateCardCeilsAndBlocksClosed(t *testing.T) {
	var gotAuth string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		if r.Method == http.MethodPatch && r.URL.Path == "/v1/cards/card-1" {
			_ = json.NewDecoder(r.Body).Decode(&gotBody)
			_ = json.NewEncoder(w).Encode(RemoteCard{
				Token:      "card-1",
				State:      CardStateOpen,
				SpendLimit: 4800,
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	c := NewClient(srv.URL+"/v1", srv.Client())

	_, err := c.UpdateCard(context.Background(), "secret-key", "card-closed", CardStateClosed, UpdateRemoteCardRequest{})
	if !errors.Is(err, ErrClosedCardNotEditable) {
		t.Fatalf("expected ErrClosedCardNotEditable, got %v", err)
	}

	limit := int64(4785)
	card, err := c.UpdateCard(context.Background(), "secret-key", "card-1", CardStateOpen, UpdateRemoteCardRequest{
		SpendLimit: &limit,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if gotAuth != "api-key secret-key" {
		t.Fatalf("unexpected Authorization header: %q", gotAuth)
	}
	if gotBody["spend_limit"] != float64(4800) {
		t.Fatalf("expected rounded-up spend_limit 4800, got %v", gotBody["spend_limit"])
	}
	if card.SpendLimit != 4800 {
		t.Fatalf("unexpected card spend_limit: %d", card.SpendLimit)
	}
}

func TestClientListPagination(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		page := r.URL.Query().Get("page")
		if r.URL.Path == "/v1/cards" {
			if page == "1" {
				_ = json.NewEncoder(w).Encode(listCardsResponse{
					Data:       []RemoteCard{{Token: "c1"}, {Token: "c2"}},
					Page:       1,
					TotalPages: 2,
				})
				return
			}
			_ = json.NewEncoder(w).Encode(listCardsResponse{
				Data:       []RemoteCard{{Token: "c3"}},
				Page:       2,
				TotalPages: 2,
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	c := NewClient(srv.URL+"/v1", srv.Client())
	cards, err := c.ListCards(context.Background(), "k")
	if err != nil {
		t.Fatalf("ListCards error: %v", err)
	}
	if len(cards) != 3 {
		t.Fatalf("expected 3 cards, got %d", len(cards))
	}
}
