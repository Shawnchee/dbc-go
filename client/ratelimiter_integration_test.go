//go:build integration

package client_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/gagliardetto/solana-go"

	"github.com/MeteoraAg/dbc-go/client"
	dbc "github.com/MeteoraAg/dbc-go/clients/go"
	"github.com/MeteoraAg/dbc-go/internal/testvalidator"
	"github.com/MeteoraAg/dbc-go/quote"
)

// Mainnet rate-limiter pool in testdata/ratelimiter: 1% cliff up to 0.01 SOL of input, then
// 85 percentage points more per further 0.01 SOL (capped at 99%). One base unit is ~25,000 lamports.
var rateLimitedMarket = market{
	config:      solana.MustPublicKeyFromBase58("qa4X1vatUZsEqCeRPMQ51gJ1LGgzCR96UyNgESJnqgL"),
	pool:        solana.MustPublicKeyFromBase58("4ci1MpifZAsgWFwDLnedjYDHwJa9Stoj5ckdZLciDYPP"),
	baseMint:    solana.MustPublicKeyFromBase58("Epzs8v7xsbvS9kZAU5fyCyWrv7febvzG8N1atp13oone"),
	baseProgram: solana.TokenProgramID,
}

// TestRateLimiter swaps on a cloned mainnet rate-limiter pool. The limiter window has no lower
// bound, so a fresh validator's slot, far below the pool's activation slot, is inside it.
func TestRateLimiter(t *testing.T) {
	v := testvalidator.Start(t, "ratelimiter")
	c, err := client.NewDbcClient(v.URL)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{v: v, c: c, trader: v.Payer}
	ctx := context.Background()
	m := rateLimitedMarket

	pool, cfg := e.readOn(ctx, t, m)
	bf := cfg.PoolFees.BaseFee
	end := pool.PoolState.ActivationPoint + bf.SecondFactor
	slot, _ := e.clock(ctx, t)
	if bf.BaseFeeMode != baseFeeRateLimiter || cfg.ActivationType != activationSlot || cfg.CollectFeeMode != collectQuoteToken || slot > end {
		t.Fatalf("fixture: base fee mode %d, activation type %d, collect mode %d, slot %d, window ends %d; want a rate limiter window open at a slot activation",
			bf.BaseFeeMode, cfg.ActivationType, cfg.CollectFeeMode, slot, end)
	}

	t.Run("BuysPayASizeBasedFee", func(t *testing.T) {
		// One reference amount or less pays the cliff; beyond it the rate climbs steeply.
		for _, c := range []struct{ amount, fee uint64 }{
			{5_000_000, 50_000},       // 1%
			{10_000_000, 100_000},     // 1%
			{30_000_000, 18_600_000},  // 62%
			{100_000_000, 87_900_000}, // 87.9%
		} {
			l := e.swapOn(ctx, t, m, false, quote.ExactIn, c.amount, nil)
			if l.slot > end {
				t.Fatalf("swap landed at slot %d, after the window end %d", l.slot, end)
			}
			if fee := l.TradingFee + l.ProtocolFee; fee != c.fee {
				t.Errorf("buy of %d paid %d in fees, want %d", c.amount, fee, c.fee)
			}
		}
	})
	t.Run("BuyOtherModes", func(t *testing.T) {
		e.swapOn(ctx, t, m, false, quote.ExactOut, 600, nil)
		e.swapOn(ctx, t, m, false, quote.PartialFill, 20_000_000, nil)
	})
	t.Run("SellPaysTheCliff", func(t *testing.T) {
		l := e.swapOn(ctx, t, m, true, quote.ExactIn, 500, nil)
		// Sells are outside the limiter, so the fee is the cliff: 1% of the output before fees.
		if r := feeRate(l.SwapQuoteResult, false); r < 0.0099 || r > 0.0101 {
			t.Errorf("sell fee rate %.4f, want the 1%% cliff", r)
		}
	})
	t.Run("BuyWithoutSysvarFails", func(t *testing.T) {
		pool, cfg := e.readOn(ctx, t, m)
		slot, ts := e.clock(ctx, t)
		q := e.mustQuote(t, m, pool, cfg, false, quote.ExactIn, 10_000_000, false, slot, ts)
		want := fmt.Sprintf("custom program error: %#x", uint32(dbc.FailToValidateSingleSwapInstructionError))
		_, err := e.v.Send(ctx, e.buyIxs(t, m, quote.ExactIn, 10_000_000, q.MinimumAmountOut, nil, false), e.trader)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v, want FailToValidateSingleSwapInstruction (%s)", err, want)
		}
		// The same buy with the sysvar lands, so the sysvar is the only difference.
		if _, err := e.v.Send(ctx, e.buyIxs(t, m, quote.ExactIn, 10_000_000, q.MinimumAmountOut, nil, true), e.trader); err != nil {
			t.Fatalf("same buy with the sysvar: %v", err)
		}
	})
}
