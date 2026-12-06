package client

import (
	"context"
	"errors"
	"testing"

	"github.com/gagliardetto/solana-go"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
	"github.com/MeteoraAg/dbc-go/quote"
)

// TestSwapQuoteRejectsOtherConfig checks the pool-config pairing before any math runs.
func TestSwapQuoteRejectsOtherConfig(t *testing.T) {
	c, err := NewDbcClient("http://127.0.0.1:8899")
	if err != nil {
		t.Fatal(err)
	}
	pool := &dbc.VirtualPool{PoolState: dbc.PoolState{Config: solana.NewWallet().PublicKey()}}
	_, err = c.SwapQuote(SwapQuoteParams{
		ConfigAddress:   solana.NewWallet().PublicKey(),
		SwapQuoteParams: quote.SwapQuoteParams{Pool: pool, Config: &dbc.PoolConfig{}, Amount: 1},
	})
	if !errors.Is(err, ErrPoolConfigMismatch) {
		t.Fatalf("err = %v, want ErrPoolConfigMismatch", err)
	}
}

// TestSwapRejectsBadMode checks the swap mode before any RPC call.
func TestSwapRejectsBadMode(t *testing.T) {
	c, err := NewDbcClient("http://127.0.0.1:8899")
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.Swap(context.Background(), SwapParams{SwapMode: quote.ExactOut + 1, Amount: 1})
	if !errors.Is(err, ErrInvalidParams) {
		t.Fatalf("err = %v, want ErrInvalidParams", err)
	}
}
