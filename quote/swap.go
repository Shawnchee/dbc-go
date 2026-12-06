package quote

import (
	"math/big"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
)

// Port of the swap math in programs/dynamic-bonding-curve/src/state/virtual_pool.rs.

// swapResult mirrors the program's SwapResult2.
type swapResult struct {
	includedFeeInputAmount uint64 // what the user pays
	excludedFeeInputAmount uint64 // what reaches the curve
	amountLeft             uint64 // unfilled input (partial fill only)
	outputAmount           uint64 // what the user receives
	nextSqrtPrice          *big.Int
	fees                   feeSplit
}

// swapState is the read-only input to one quote.
type swapState struct {
	pool         *dbc.PoolState
	config       *dbc.PoolConfig
	baseFee      baseFee
	mode         feeMode
	dir          tradeDirection
	currentPoint uint64
	firstSwap    bool // the creator's first swap pays the minimum base fee, without the dynamic fee
}

func (s *swapState) feeNumeratorFromIncluded(amount uint64) (uint64, error) {
	if s.firstSwap {
		return s.baseFee.minNumerator()
	}
	n, err := s.baseFee.numeratorFromIncluded(s.currentPoint, s.pool.ActivationPoint, s.dir, amount)
	if err != nil {
		return 0, err
	}
	return totalFeeNumerator(s.config.PoolFees, s.pool.VolatilityTracker, n)
}

func (s *swapState) feeNumeratorFromExcluded(amount uint64) (uint64, error) {
	if s.firstSwap {
		return s.baseFee.minNumerator()
	}
	n, err := s.baseFee.numeratorFromExcluded(s.currentPoint, s.pool.ActivationPoint, s.dir, amount)
	if err != nil {
		return 0, err
	}
	return totalFeeNumerator(s.config.PoolFees, s.pool.VolatilityTracker, n)
}

// walk runs the curve for an input amount, stopping early at the migration price on a buy.
func (s *swapState) walk(amountIn uint64) (curveResult, error) {
	if s.dir == baseToQuote {
		return s.baseToQuoteFromIn(amountIn)
	}
	return s.quoteToBaseFromIn(amountIn, bigU128(s.config.MigrationSqrtPrice))
}

// exactIn ports get_swap_result_from_exact_input. The fee is priced on the full input
// even when it is charged on the output.
func (s *swapState) exactIn(amountIn uint64) (swapResult, error) {
	num, err := s.feeNumeratorFromIncluded(amountIn)
	if err != nil {
		return swapResult{}, err
	}
	var fees feeSplit
	actualIn := amountIn
	if s.mode.feesOnInput {
		if actualIn, fees, err = feeOnAmount(num, amountIn, s.mode.hasReferral); err != nil {
			return swapResult{}, err
		}
	}
	cr, err := s.walk(actualIn)
	if err != nil {
		return swapResult{}, err
	}
	if cr.amountLeft != 0 {
		return swapResult{}, ErrInsufficientLiquidity
	}
	out := cr.output
	if !s.mode.feesOnInput {
		if out, fees, err = feeOnAmount(num, cr.output, s.mode.hasReferral); err != nil {
			return swapResult{}, err
		}
	}
	return swapResult{
		includedFeeInputAmount: amountIn,
		excludedFeeInputAmount: actualIn,
		outputAmount:           out,
		nextSqrtPrice:          cr.nextSqrtPrice,
		fees:                   fees,
	}, nil
}

// partialFill ports get_swap_result_from_partial_input: like exactIn, but if the curve
// fills only part of the input, it charges only that part.
func (s *swapState) partialFill(amountIn uint64) (swapResult, error) {
	num, err := s.feeNumeratorFromIncluded(amountIn)
	if err != nil {
		return swapResult{}, err
	}
	var fees feeSplit
	actualIn := amountIn
	if s.mode.feesOnInput {
		if actualIn, fees, err = feeOnAmount(num, amountIn, s.mode.hasReferral); err != nil {
			return swapResult{}, err
		}
	}
	cr, err := s.walk(actualIn)
	if err != nil {
		return swapResult{}, err
	}
	included := amountIn
	if cr.amountLeft != 0 {
		if actualIn, err = subU64(actualIn, cr.amountLeft); err != nil {
			return swapResult{}, err
		}
		included = actualIn
		if s.mode.feesOnInput {
			// Re-price the fee on the consumed part, grossing it up from the curve side.
			n, err := s.feeNumeratorFromExcluded(actualIn)
			if err != nil {
				return swapResult{}, err
			}
			var fee uint64
			if included, fee, err = includedFeeAmount(n, actualIn); err != nil {
				return swapResult{}, err
			}
			if fees, err = splitFees(fee, s.mode.hasReferral); err != nil {
				return swapResult{}, err
			}
		}
	}
	out := cr.output
	if !s.mode.feesOnInput {
		// Uses the numerator priced on the full input, as the program does.
		if out, fees, err = feeOnAmount(num, cr.output, s.mode.hasReferral); err != nil {
			return swapResult{}, err
		}
	}
	return swapResult{
		includedFeeInputAmount: included,
		excludedFeeInputAmount: actualIn,
		amountLeft:             cr.amountLeft,
		outputAmount:           out,
		nextSqrtPrice:          cr.nextSqrtPrice,
		fees:                   fees,
	}, nil
}

// exactOut ports get_swap_result_from_exact_output: gross the output up by the fee if
// the fee is on the output, run the curve backwards, then gross the input up if the fee is on the input.
func (s *swapState) exactOut(amountOut uint64) (swapResult, error) {
	var fees feeSplit
	curveOut := amountOut
	if !s.mode.feesOnInput {
		num, err := s.feeNumeratorFromExcluded(amountOut)
		if err != nil {
			return swapResult{}, err
		}
		var fee uint64
		if curveOut, fee, err = includedFeeAmount(num, amountOut); err != nil {
			return swapResult{}, err
		}
		if fees, err = splitFees(fee, s.mode.hasReferral); err != nil {
			return swapResult{}, err
		}
	}
	var cr curveResult
	var err error
	if s.dir == baseToQuote {
		cr, err = s.baseToQuoteFromOut(curveOut)
	} else {
		cr, err = s.quoteToBaseFromOut(curveOut)
	}
	if err != nil {
		return swapResult{}, err
	}
	if cr.nextSqrtPrice.Cmp(bigU128(s.config.MigrationSqrtPrice)) > 0 {
		return swapResult{}, ErrInsufficientLiquidity
	}
	included := cr.input
	if s.mode.feesOnInput {
		num, err := s.feeNumeratorFromExcluded(cr.input)
		if err != nil {
			return swapResult{}, err
		}
		var fee uint64
		if included, fee, err = includedFeeAmount(num, cr.input); err != nil {
			return swapResult{}, err
		}
		if fees, err = splitFees(fee, s.mode.hasReferral); err != nil {
			return swapResult{}, err
		}
	}
	return swapResult{
		includedFeeInputAmount: included,
		excludedFeeInputAmount: cr.input,
		outputAmount:           amountOut,
		nextSqrtPrice:          cr.nextSqrtPrice,
		fees:                   fees,
	}, nil
}

// curveResult is one walk along the curve.
type curveResult struct {
	input, output, amountLeft uint64
	nextSqrtPrice             *big.Int
}

// The curve is a list of (sqrt_price, liquidity) points. Segment i spans from point i-1
// (or sqrt_start_price) up to point i and holds curve[i].liquidity. Unused points are zero.

func (s *swapState) point(i int) (sqrtPrice, liquidity *big.Int) {
	p := s.config.Curve[i]
	return bigU128(p.SqrtPrice), bigU128(p.Liquidity)
}

// baseToQuoteFromIn ports calculate_base_to_quote_from_amount_in: a sell walks down the curve.
func (s *swapState) baseToQuoteFromIn(amountIn uint64) (curveResult, error) {
	var total uint64
	cur := bigU128(s.pool.SqrtPrice)
	left := amountIn
	for i := len(s.config.Curve) - 2; i >= 0; i-- {
		sp, liq := s.point(i)
		if sp.Sign() == 0 || liq.Sign() == 0 {
			continue
		}
		if sp.Cmp(cur) >= 0 {
			continue
		}
		_, segLiq := s.point(i + 1)
		maxIn, err := deltaBase256(sp, cur, segLiq, roundUp)
		if err != nil {
			return curveResult{}, err
		}
		if bigU64(left).Cmp(maxIn) < 0 {
			next, err := nextSqrtPriceFromInput(cur, segLiq, left, true)
			if err != nil {
				return curveResult{}, err
			}
			out, err := deltaQuote(next, cur, segLiq, roundDown)
			if err != nil {
				return curveResult{}, err
			}
			if total, err = addU64(total, out); err != nil {
				return curveResult{}, err
			}
			return curveResult{output: total, nextSqrtPrice: next}, nil
		}
		out, err := deltaQuote(sp, cur, segLiq, roundDown)
		if err != nil {
			return curveResult{}, err
		}
		if total, err = addU64(total, out); err != nil {
			return curveResult{}, err
		}
		cur = sp
		left -= maxIn.Uint64() // maxIn <= left here
	}
	if left == 0 {
		return curveResult{output: total, nextSqrtPrice: cur}, nil
	}
	// The first segment ends at sqrt_start_price; what it cannot absorb stays in amountLeft.
	start := bigU128(s.config.SqrtStartPrice)
	_, liq0 := s.point(0)
	next, err := nextSqrtPriceFromInput(cur, liq0, left, true)
	if err != nil {
		return curveResult{}, err
	}
	if next.Cmp(start) < 0 {
		next = start
		in, err := deltaBase(next, cur, liq0, roundUp)
		if err != nil {
			return curveResult{}, err
		}
		if left, err = subU64(left, in); err != nil {
			return curveResult{}, err
		}
	} else {
		left = 0
	}
	out, err := deltaQuote(next, cur, liq0, roundDown)
	if err != nil {
		return curveResult{}, err
	}
	if total, err = addU64(total, out); err != nil {
		return curveResult{}, err
	}
	return curveResult{output: total, amountLeft: left, nextSqrtPrice: next}, nil
}

// quoteToBaseFromIn ports calculate_quote_to_base_from_amount_in: a buy walks up the curve
// and stops at stop (the migration price), leaving the rest in amountLeft.
func (s *swapState) quoteToBaseFromIn(amountIn uint64, stop *big.Int) (curveResult, error) {
	var total uint64
	cur := bigU128(s.pool.SqrtPrice)
	left := amountIn
	for i := range s.config.Curve {
		sp, liq := s.point(i)
		if sp.Sign() == 0 || liq.Sign() == 0 {
			break
		}
		ref := sp
		if stop.Cmp(sp) < 0 {
			ref = stop
		}
		if ref.Cmp(cur) <= 0 {
			continue
		}
		maxIn, err := deltaQuote256(cur, ref, liq, roundUp)
		if err != nil {
			return curveResult{}, err
		}
		if bigU64(left).Cmp(maxIn) < 0 {
			next, err := nextSqrtPriceFromInput(cur, liq, left, false)
			if err != nil {
				return curveResult{}, err
			}
			out, err := deltaBase(cur, next, liq, roundDown)
			if err != nil {
				return curveResult{}, err
			}
			if total, err = addU64(total, out); err != nil {
				return curveResult{}, err
			}
			return curveResult{output: total, nextSqrtPrice: next}, nil
		}
		out, err := deltaBase(cur, ref, liq, roundDown)
		if err != nil {
			return curveResult{}, err
		}
		if total, err = addU64(total, out); err != nil {
			return curveResult{}, err
		}
		cur = ref
		left -= maxIn.Uint64() // maxIn <= left here
		if ref.Cmp(stop) == 0 {
			break
		}
	}
	return curveResult{output: total, amountLeft: left, nextSqrtPrice: cur}, nil
}

// baseToQuoteFromOut ports calculate_base_to_quote_from_amount_out: the base a sell needs
// for a given quote output.
func (s *swapState) baseToQuoteFromOut(amountOut uint64) (curveResult, error) {
	var total uint64
	cur := bigU128(s.pool.SqrtPrice)
	left := amountOut
	for i := len(s.config.Curve) - 2; i >= 0; i-- {
		sp, liq := s.point(i)
		if sp.Sign() == 0 || liq.Sign() == 0 {
			continue
		}
		if sp.Cmp(cur) >= 0 {
			continue
		}
		_, segLiq := s.point(i + 1)
		maxOut, err := deltaQuote256(sp, cur, segLiq, roundDown)
		if err != nil {
			return curveResult{}, err
		}
		if bigU64(left).Cmp(maxOut) < 0 {
			next, err := nextSqrtPriceFromOutput(cur, segLiq, left, true)
			if err != nil {
				return curveResult{}, err
			}
			in, err := deltaBase(next, cur, segLiq, roundUp)
			if err != nil {
				return curveResult{}, err
			}
			if total, err = addU64(total, in); err != nil {
				return curveResult{}, err
			}
			return curveResult{input: total, nextSqrtPrice: next}, nil
		}
		in, err := deltaBase(sp, cur, segLiq, roundUp)
		if err != nil {
			return curveResult{}, err
		}
		if total, err = addU64(total, in); err != nil {
			return curveResult{}, err
		}
		cur = sp
		left -= maxOut.Uint64() // maxOut <= left here
	}
	if left == 0 {
		return curveResult{input: total, nextSqrtPrice: cur}, nil
	}
	start := bigU128(s.config.SqrtStartPrice)
	_, liq0 := s.point(0)
	maxOut, err := deltaQuote256(start, cur, liq0, roundDown)
	if err != nil {
		return curveResult{}, err
	}
	if bigU64(left).Cmp(maxOut) > 0 {
		return curveResult{}, ErrInsufficientLiquidity
	}
	next, err := nextSqrtPriceFromOutput(cur, liq0, left, true)
	if err != nil {
		return curveResult{}, err
	}
	if next.Cmp(start) < 0 {
		return curveResult{}, ErrInsufficientLiquidity
	}
	in, err := deltaBase(next, cur, liq0, roundUp)
	if err != nil {
		return curveResult{}, err
	}
	if total, err = addU64(total, in); err != nil {
		return curveResult{}, err
	}
	return curveResult{input: total, nextSqrtPrice: next}, nil
}

// quoteToBaseFromOut ports calculate_quote_to_base_from_amount_out: the quote a buy needs
// for a given base output.
func (s *swapState) quoteToBaseFromOut(amountOut uint64) (curveResult, error) {
	var total uint64
	cur := bigU128(s.pool.SqrtPrice)
	left := amountOut
	for i := range s.config.Curve {
		sp, liq := s.point(i)
		if sp.Sign() == 0 || liq.Sign() == 0 {
			break
		}
		if sp.Cmp(cur) <= 0 {
			continue
		}
		maxOut, err := deltaBase256(cur, sp, liq, roundDown)
		if err != nil {
			return curveResult{}, err
		}
		if bigU64(left).Cmp(maxOut) < 0 {
			next, err := nextSqrtPriceFromOutput(cur, liq, left, false)
			if err != nil {
				return curveResult{}, err
			}
			in, err := deltaQuote(cur, next, liq, roundUp)
			if err != nil {
				return curveResult{}, err
			}
			if total, err = addU64(total, in); err != nil {
				return curveResult{}, err
			}
			return curveResult{input: total, nextSqrtPrice: next}, nil
		}
		in, err := deltaQuote(cur, sp, liq, roundUp)
		if err != nil {
			return curveResult{}, err
		}
		if total, err = addU64(total, in); err != nil {
			return curveResult{}, err
		}
		cur = sp
		left -= maxOut.Uint64() // maxOut <= left here
	}
	if left != 0 {
		return curveResult{}, ErrAmountLeftIsNotZero
	}
	return curveResult{input: total, nextSqrtPrice: cur}, nil
}
