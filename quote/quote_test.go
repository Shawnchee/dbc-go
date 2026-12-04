package quote

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"testing"

	bin "github.com/gagliardetto/binary"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
)

// testdata/swap_quote_vectors.json holds results computed by the program's own Rust quote
// functions on two mainnet pools and on copies with other fee settings. testdata/goldengen
// regenerates it.
type vectorFile struct {
	Scenarios []struct {
		Name   string       `json:"name"`
		Config string       `json:"config"`
		Pool   string       `json:"pool"`
		Cases  []vectorCase `json:"cases"`
	} `json:"scenarios"`
}

type vectorCase struct {
	Name             string `json:"name"`
	SwapMode         uint8  `json:"swap_mode"`
	SwapBaseForQuote bool   `json:"swap_base_for_quote"`
	Amount           uint64 `json:"amount"`
	HasReferral      bool   `json:"has_referral"`
	FirstSwap        bool   `json:"first_swap"`
	CurrentSlot      uint64 `json:"current_slot"`
	CurrentTimestamp uint64 `json:"current_timestamp"`
	Error            string `json:"error"`
	Expected         *struct {
		IncludedFeeInputAmount uint64 `json:"included_fee_input_amount"`
		ExcludedFeeInputAmount uint64 `json:"excluded_fee_input_amount"`
		AmountLeft             uint64 `json:"amount_left"`
		OutputAmount           uint64 `json:"output_amount"`
		NextSqrtPrice          string `json:"next_sqrt_price"`
		TradingFee             uint64 `json:"trading_fee"`
		ProtocolFee            uint64 `json:"protocol_fee"`
		ReferralFee            uint64 `json:"referral_fee"`
	} `json:"expected"`
}

var errorsByName = map[string]error{
	"AmountIsZero":          ErrAmountIsZero,
	"PoolIsCompleted":       ErrPoolIsCompleted,
	"InsufficientLiquidity": ErrInsufficientLiquidity,
	"AmountLeftIsNotZero":   ErrAmountLeftIsNotZero,
	"ExceededInputAmount":   ErrExceededInputAmount,
}

func decodeHex[T any](t *testing.T, s string) *T {
	t.Helper()
	raw, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	var v T
	if err := bin.NewBorshDecoder(raw).Decode(&v); err != nil {
		t.Fatalf("decode %T: %v", v, err)
	}
	return &v
}

func TestSwapQuoteMatchesProgramVectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/swap_quote_vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var f vectorFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, sc := range f.Scenarios {
		config := decodeHex[dbc.PoolConfig](t, sc.Config)
		pool := decodeHex[dbc.VirtualPool](t, sc.Pool)
		for _, c := range sc.Cases {
			n++
			t.Run(sc.Name+"/"+c.Name, func(t *testing.T) {
				params := SwapQuoteParams{
					Pool:                           pool,
					Config:                         config,
					SwapBaseForQuote:               c.SwapBaseForQuote,
					SwapMode:                       SwapMode(c.SwapMode),
					Amount:                         c.Amount,
					HasReferral:                    c.HasReferral,
					CurrentSlot:                    c.CurrentSlot,
					CurrentTimestamp:               c.CurrentTimestamp,
					EligibleForFirstSwapWithMinFee: c.FirstSwap,
				}
				got, err := quoteSwap(params)
				if c.Error != "" {
					want, ok := errorsByName[c.Error]
					if !ok {
						t.Fatalf("no Go error for program error %s", c.Error)
					}
					if !errors.Is(err, want) {
						t.Fatalf("err = %v, want %v", err, want)
					}
					return
				}
				if err != nil {
					t.Fatalf("SwapQuote: %v", err)
				}
				e := c.Expected
				wantPrice, _ := new(big.Int).SetString(e.NextSqrtPrice, 10)
				check := func(field string, got, want uint64) {
					if got != want {
						t.Errorf("%s = %d, want %d", field, got, want)
					}
				}
				check("included_fee_input_amount", got.includedFeeInputAmount, e.IncludedFeeInputAmount)
				check("excluded_fee_input_amount", got.excludedFeeInputAmount, e.ExcludedFeeInputAmount)
				check("amount_left", got.amountLeft, e.AmountLeft)
				check("output_amount", got.outputAmount, e.OutputAmount)
				check("trading_fee", got.fees.trading, e.TradingFee)
				check("protocol_fee", got.fees.protocol, e.ProtocolFee)
				check("referral_fee", got.fees.referral, e.ReferralFee)
				if got.nextSqrtPrice.Cmp(wantPrice) != 0 {
					t.Errorf("next_sqrt_price = %s, want %s", got.nextSqrtPrice, wantPrice)
				}

				// The public result is the same numbers, with zero slippage.
				pub, err := SwapQuote(params)
				if err != nil {
					t.Fatalf("SwapQuote: %v", err)
				}
				check("AmountIn", pub.AmountIn, e.IncludedFeeInputAmount)
				check("AmountOut", pub.AmountOut, e.OutputAmount)
				check("MinimumAmountOut", pub.MinimumAmountOut, e.OutputAmount)
				check("MaximumAmountIn", pub.MaximumAmountIn, e.IncludedFeeInputAmount)
				check("TradingFee", pub.TradingFee, e.TradingFee)
				check("ProtocolFee", pub.ProtocolFee, e.ProtocolFee)
				check("ReferralFee", pub.ReferralFee, e.ReferralFee)
				if pub.NextSqrtPrice.Cmp(wantPrice) != 0 {
					t.Errorf("NextSqrtPrice = %s, want %s", pub.NextSqrtPrice, wantPrice)
				}
			})
		}
	}
	if n < 100 {
		t.Fatalf("only %d vectors loaded", n)
	}
}
