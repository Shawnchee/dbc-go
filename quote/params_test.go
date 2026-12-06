package quote

import (
	"encoding/json"
	"errors"
	"os"
	"testing"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
)

// loadScenario returns the pool and config of one vector scenario.
func loadScenario(t *testing.T, name string) (*dbc.VirtualPool, *dbc.PoolConfig) {
	t.Helper()
	raw, err := os.ReadFile("testdata/swap_quote_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var f vectorFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	for _, sc := range f.Scenarios {
		if sc.Name == name {
			return decodeHex[dbc.VirtualPool](t, sc.Pool), decodeHex[dbc.PoolConfig](t, sc.Config)
		}
	}
	t.Fatalf("no scenario %q", name)
	return nil, nil
}

func TestSwapQuoteSlippage(t *testing.T) {
	pool, config := loadScenario(t, "quote_fee_flat")
	base := SwapQuoteParams{Pool: pool, Config: config, Amount: 1_000_000_000, CurrentSlot: pool.PoolState.ActivationPoint + 1000}

	in := base
	in.SlippageBps = 100 // 1%
	got, err := SwapQuote(in)
	if err != nil {
		t.Fatal(err)
	}
	// Floor of 99% of the output; the input bound stays exact.
	if want := got.AmountOut * 9900 / 10000; got.MinimumAmountOut != want {
		t.Errorf("MinimumAmountOut = %d, want %d", got.MinimumAmountOut, want)
	}
	if got.MaximumAmountIn != got.AmountIn {
		t.Errorf("exact-in MaximumAmountIn = %d, want AmountIn %d", got.MaximumAmountIn, got.AmountIn)
	}

	out := base
	out.SwapMode = ExactOut
	out.Amount = 100_000_000_000
	out.SlippageBps = 100
	got, err = SwapQuote(out)
	if err != nil {
		t.Fatal(err)
	}
	if want := got.AmountIn * 10100 / 10000; got.MaximumAmountIn != want {
		t.Errorf("MaximumAmountIn = %d, want %d", got.MaximumAmountIn, want)
	}
	if got.MinimumAmountOut != out.Amount {
		t.Errorf("exact-out MinimumAmountOut = %d, want %d", got.MinimumAmountOut, out.Amount)
	}

	all := base
	all.SlippageBps = 10_000
	if got, err = SwapQuote(all); err != nil || got.MinimumAmountOut != 0 {
		t.Errorf("10000 bps: MinimumAmountOut = %d, err = %v; want 0, nil", got.MinimumAmountOut, err)
	}
}

func TestSwapQuoteRejects(t *testing.T) {
	pool, config := loadScenario(t, "quote_fee_flat")
	valid := SwapQuoteParams{Pool: pool, Config: config, Amount: 1_000_000_000, CurrentSlot: pool.PoolState.ActivationPoint + 1000}
	if _, err := SwapQuote(valid); err != nil {
		t.Fatalf("valid params: %v", err)
	}

	withFlag := *config
	withFlag.TransferFeeFlag = 1
	t22Quote := *config
	t22Quote.QuoteTokenFlag = 1
	badMode := *config
	badMode.CollectFeeMode = 2
	badBaseFee := *config
	badBaseFee.PoolFees.BaseFee.BaseFeeMode = 3
	badActivation := *config
	badActivation.ActivationType = 2
	beforeActivation := *config
	beforeActivation.PoolFees.BaseFee.SecondFactor = 60 // a scheduler period, so elapsed time is read

	cases := []struct {
		name string
		edit func(p *SwapQuoteParams)
		want error
	}{
		{"nil pool", func(p *SwapQuoteParams) { p.Pool = nil }, ErrInvalidParams},
		{"unknown swap mode", func(p *SwapQuoteParams) { p.SwapMode = 3 }, ErrInvalidParams},
		{"slippage over 100%", func(p *SwapQuoteParams) { p.SlippageBps = 10_001 }, ErrInvalidParams},
		{"base transfer fee", func(p *SwapQuoteParams) { p.BaseMintTransferFee = &TransferFee{BasisPoints: 100, MaximumFee: 1} }, ErrUnsupported},
		{"quote transfer fee", func(p *SwapQuoteParams) { p.QuoteMintTransferFee = &TransferFee{BasisPoints: 1, MaximumFee: 1 << 40} }, ErrUnsupported},
		{"config transfer fee, none given", func(p *SwapQuoteParams) { p.Config = &withFlag }, ErrInvalidParams},
		{"Token-2022 quote mint, no fee given", func(p *SwapQuoteParams) { p.Config = &t22Quote }, ErrInvalidParams},
		{"unknown collect fee mode", func(p *SwapQuoteParams) { p.Config = &badMode }, ErrInvalidPool},
		{"unknown base fee mode", func(p *SwapQuoteParams) { p.Config = &badBaseFee }, ErrInvalidPool},
		{"unknown activation type", func(p *SwapQuoteParams) { p.Config = &badActivation }, ErrInvalidPool},
		{"before activation", func(p *SwapQuoteParams) {
			p.Config = &beforeActivation
			p.CurrentSlot = pool.PoolState.ActivationPoint - 1
		}, ErrMathOverflow},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := valid
			c.edit(&p)
			if _, err := SwapQuote(p); !errors.Is(err, c.want) {
				t.Fatalf("err = %v, want %v", err, c.want)
			}
		})
	}

	// A zero fee is no fee, as on chain.
	zero := valid
	zero.BaseMintTransferFee = &TransferFee{BasisPoints: 0, MaximumFee: 100}
	zero.QuoteMintTransferFee = &TransferFee{BasisPoints: 100, MaximumFee: 0}
	if _, err := SwapQuote(zero); err != nil {
		t.Errorf("zero transfer fees: %v", err)
	}
}
