// Package quote computes DBC swap quotes offline, with the program's integer math and rounding.
//
// It ports the swap path of the dynamic-bonding-curve program (process_swap.rs and
// state/virtual_pool.rs). A quote needs no RPC call: the caller passes the pool, its
// config, and the current slot and timestamp. Anything the quote cannot reproduce
// exactly returns an error instead of an amount.
package quote

import (
	"fmt"
	"math/big"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
)

// SwapMode selects how the amount is read. Values match the program's swap2 swap_mode.
type SwapMode uint8

const (
	// ExactIn spends exactly Amount of the input token, or fails.
	ExactIn SwapMode = 0
	// PartialFill spends up to Amount, stopping where the curve ends (migration price or start price).
	PartialFill SwapMode = 1
	// ExactOut receives exactly Amount of the output token, or fails.
	ExactOut SwapMode = 2
)

// TransferFee is a Token-2022 mint's transfer fee for the current epoch.
type TransferFee struct {
	BasisPoints uint16
	MaximumFee  uint64
}

// tokenFlagToken2022 is TokenProgramFlags::TokenProgram2022 (utils/token.rs).
const tokenFlagToken2022 = 1

// isZero matches the program: either field zero means no fee (utils/token.rs ZeroTransferFee).
func (f *TransferFee) isZero() bool {
	return f == nil || f.BasisPoints == 0 || f.MaximumFee == 0
}

// SwapQuoteParams is the input to SwapQuote.
type SwapQuoteParams struct {
	// Pool and Config are the pool account and its config account, as decoded by the generated client.
	Pool   *dbc.VirtualPool
	Config *dbc.PoolConfig
	// SwapBaseForQuote is true to sell base for quote, false to buy base with quote.
	SwapBaseForQuote bool
	// SwapMode selects exact-in, partial fill or exact-out.
	SwapMode SwapMode
	// Amount is the input for ExactIn and PartialFill, and the output for ExactOut.
	Amount uint64
	// SlippageBps widens MinimumAmountOut or MaximumAmountIn, from 0 to 10_000.
	SlippageBps uint16
	// HasReferral is true when the swap passes a referral token account.
	HasReferral bool
	// CurrentSlot and CurrentTimestamp are the chain clock the swap will see. Set both:
	// the config's activation type picks one, and zero is read as a real time.
	CurrentSlot      uint64
	CurrentTimestamp uint64
	// EligibleForFirstSwapWithMinFee is true only when the swap is sent at top level, in the
	// same transaction as, and after, the pool's initialize instruction.
	EligibleForFirstSwapWithMinFee bool
	// BaseMintTransferFee and QuoteMintTransferFee are the mints' current-epoch Token-2022
	// transfer fees. Nil means none; a Token-2022 quote mint needs a value (zero if it has
	// no fee). A non-zero fee is not supported.
	BaseMintTransferFee  *TransferFee
	QuoteMintTransferFee *TransferFee
}

// SwapQuoteResult is what the program would do with the swap.
type SwapQuoteResult struct {
	// AmountIn is what the user pays, fees included. For a partial fill it is the part the pool takes.
	AmountIn uint64
	// AmountOut is what the user receives, fees excluded.
	AmountOut uint64
	// MinimumAmountOut is AmountOut less slippage (ExactIn, PartialFill), or AmountOut (ExactOut).
	MinimumAmountOut uint64
	// MaximumAmountIn is AmountIn plus slippage (ExactOut), or AmountIn (ExactIn, PartialFill).
	MaximumAmountIn uint64
	// TradingFee goes to the partner and creator, ProtocolFee to the protocol, ReferralFee to the referrer.
	// They are in the quote token, except on a buy with fees in the output token, where they are in base.
	TradingFee  uint64
	ProtocolFee uint64
	ReferralFee uint64
	// NextSqrtPrice is the pool's sqrt price after the swap, in Q64.64.
	NextSqrtPrice *big.Int
}

// activationType values (utils/activation_handler.rs ActivationType).
const (
	activationSlot      = 0
	activationTimestamp = 1
)

// SwapQuote returns the result the program would produce for the swap.
func SwapQuote(p SwapQuoteParams) (SwapQuoteResult, error) {
	r, err := quoteSwap(p)
	if err != nil {
		return SwapQuoteResult{}, err
	}
	return withSlippage(r, p.SwapMode, p.SlippageBps)
}

// quoteSwap validates the input in the order of process_swap.rs, then runs one swap mode
// (swap_exact_in.rs, swap_partial_fill.rs, swap_exact_out.rs).
func quoteSwap(p SwapQuoteParams) (swapResult, error) {
	if p.Pool == nil || p.Config == nil {
		return swapResult{}, fmt.Errorf("%w: pool and config are required", ErrInvalidParams)
	}
	if p.SwapMode > ExactOut {
		return swapResult{}, fmt.Errorf("%w: swap mode %d", ErrInvalidParams, p.SwapMode)
	}
	// Same bound as the TypeScript SDK (math/swapQuote.ts assertSlippageBps).
	if p.SlippageBps > basisPointMax {
		return swapResult{}, fmt.Errorf("%w: slippage %d bps is over 10000", ErrInvalidParams, p.SlippageBps)
	}
	if !p.BaseMintTransferFee.isZero() || !p.QuoteMintTransferFee.isZero() {
		return swapResult{}, fmt.Errorf("%w: mint with a transfer fee", ErrUnsupported)
	}
	// Our check: the config records a base transfer fee (config.rs has_base_transfer_fee), so nil is a caller mistake.
	if p.Config.TransferFeeFlag == 1 && p.BaseMintTransferFee == nil {
		return swapResult{}, fmt.Errorf("%w: config has a base transfer fee but BaseMintTransferFee is nil", ErrInvalidParams)
	}
	// Our check: a badged Token-2022 quote mint may carry a transfer fee (utils/token.rs get_mint_score).
	if p.Config.QuoteTokenFlag == tokenFlagToken2022 && p.QuoteMintTransferFee == nil {
		return swapResult{}, fmt.Errorf("%w: quote mint is Token-2022; pass its transfer fee (zero if none)", ErrInvalidParams)
	}
	if p.Amount == 0 {
		return swapResult{}, ErrAmountIsZero
	}

	var currentPoint uint64
	switch p.Config.ActivationType {
	case activationSlot:
		currentPoint = p.CurrentSlot
	case activationTimestamp:
		currentPoint = p.CurrentTimestamp
	default:
		return swapResult{}, fmt.Errorf("%w: activation type %d", ErrInvalidPool, p.Config.ActivationType)
	}
	pool := &p.Pool.PoolState
	if pool.QuoteReserve >= p.Config.MigrationQuoteThreshold {
		return swapResult{}, ErrPoolIsCompleted
	}
	dir := quoteToBase
	if p.SwapBaseForQuote {
		dir = baseToQuote
	}
	mode, err := getFeeMode(p.Config.CollectFeeMode, dir, p.HasReferral)
	if err != nil {
		return swapResult{}, fmt.Errorf("%w: collect fee mode %d", err, p.Config.CollectFeeMode)
	}
	bf, err := newBaseFee(p.Config.PoolFees.BaseFee)
	if err != nil {
		return swapResult{}, fmt.Errorf("%w: base fee mode %d", err, p.Config.PoolFees.BaseFee.BaseFeeMode)
	}
	s := &swapState{
		pool:         pool,
		config:       p.Config,
		baseFee:      bf,
		mode:         mode,
		dir:          dir,
		currentPoint: currentPoint,
		// The program also rejects a referral and requires the pool's first swap.
		firstSwap: p.EligibleForFirstSwapWithMinFee && p.Config.EnableFirstSwapWithMinFee == 1 &&
			pool.HasSwap == 0 && !p.HasReferral,
	}

	switch p.SwapMode {
	case ExactIn:
		return s.exactIn(p.Amount)
	case PartialFill:
		r, err := s.partialFill(p.Amount)
		if err != nil {
			return swapResult{}, err
		}
		// Re-pricing the fee on the consumed part can round above the input given.
		if r.includedFeeInputAmount > p.Amount {
			return swapResult{}, ErrExceededInputAmount
		}
		return r, nil
	default:
		return s.exactOut(p.Amount)
	}
}

// withSlippage adds the slippage bounds. Both round down, as in the TypeScript SDK
// (math/swapQuote.ts minimumAmountOutWithSlippage, maximumAmountInWithSlippage).
func withSlippage(r swapResult, mode SwapMode, bps uint16) (SwapQuoteResult, error) {
	out := SwapQuoteResult{
		AmountIn:         r.includedFeeInputAmount,
		AmountOut:        r.outputAmount,
		MinimumAmountOut: r.outputAmount,
		MaximumAmountIn:  r.includedFeeInputAmount,
		TradingFee:       r.fees.trading,
		ProtocolFee:      r.fees.protocol,
		ReferralFee:      r.fees.referral,
		NextSqrtPrice:    r.nextSqrtPrice,
	}
	var err error
	if mode == ExactOut {
		out.MaximumAmountIn, err = mulDivU64(r.includedFeeInputAmount, basisPointMax+uint64(bps), basisPointMax, roundDown)
	} else {
		out.MinimumAmountOut, err = mulDivU64(r.outputAmount, basisPointMax-uint64(bps), basisPointMax, roundDown)
	}
	if err != nil {
		return SwapQuoteResult{}, err
	}
	return out, nil
}
