package quote

import "math/big"

// Port of programs/dynamic-bonding-curve/src/curve.rs. Sqrt prices are Q64.64 fixed point.

const resolution = 64 // curve.rs RESOLUTION

// deltaBase256 is L * (upper - lower) / (upper * lower): base tokens between two sqrt prices.
func deltaBase256(lower, upper, liquidity *big.Int, r rounding) (*big.Int, error) {
	if upper.Cmp(lower) < 0 {
		return nil, ErrMathOverflow
	}
	den := new(big.Int).Mul(lower, upper)
	if den.Sign() == 0 {
		return nil, ErrMathOverflow
	}
	return mulDivU256(liquidity, new(big.Int).Sub(upper, lower), den, r)
}

func deltaBase(lower, upper, liquidity *big.Int, r rounding) (uint64, error) {
	d, err := deltaBase256(lower, upper, liquidity, r)
	if err != nil {
		return 0, err
	}
	return toU64(d)
}

// deltaQuote256 is L * (upper - lower) >> 128: quote tokens between two sqrt prices.
func deltaQuote256(lower, upper, liquidity *big.Int, r rounding) (*big.Int, error) {
	if upper.Cmp(lower) < 0 {
		return nil, ErrMathOverflow
	}
	prod := new(big.Int).Mul(liquidity, new(big.Int).Sub(upper, lower))
	return divRound(prod, new(big.Int).Lsh(big.NewInt(1), 2*resolution), r), nil
}

func deltaQuote(lower, upper, liquidity *big.Int, r rounding) (uint64, error) {
	d, err := deltaQuote256(lower, upper, liquidity, r)
	if err != nil {
		return 0, err
	}
	return toU64(d)
}

// nextSqrtPriceFromInput moves the price for an input amount, rounding so it never overshoots.
func nextSqrtPriceFromInput(sqrtPrice, liquidity *big.Int, amountIn uint64, baseForQuote bool) (*big.Int, error) {
	if sqrtPrice.Sign() == 0 || liquidity.Sign() == 0 {
		return nil, ErrMathOverflow
	}
	if baseForQuote {
		// sqrtP * L / (L + amount * sqrtP), rounded up
		if amountIn == 0 {
			return new(big.Int).Set(sqrtPrice), nil
		}
		den := new(big.Int).Add(liquidity, new(big.Int).Mul(bigU64(amountIn), sqrtPrice))
		p, err := mulDivU256(liquidity, sqrtPrice, den, roundUp)
		if err != nil {
			return nil, err
		}
		return checkU128(p)
	}
	// sqrtP + (amount << 128) / L, rounded down
	q := new(big.Int).Quo(new(big.Int).Lsh(bigU64(amountIn), 2*resolution), liquidity)
	return checkU128(q.Add(q, sqrtPrice))
}

// nextSqrtPriceFromOutput moves the price for an output amount, rounding so the output is met.
func nextSqrtPriceFromOutput(sqrtPrice, liquidity *big.Int, amountOut uint64, baseForQuote bool) (*big.Int, error) {
	if sqrtPrice.Sign() == 0 || liquidity.Sign() == 0 {
		return nil, ErrMathOverflow
	}
	if baseForQuote {
		// sqrtP - ceil((amount << 128) / L)
		q := divRound(new(big.Int).Lsh(bigU64(amountOut), 128), liquidity, roundUp)
		return checkU128(q.Sub(sqrtPrice, q))
	}
	// sqrtP * L / (L - amount * sqrtP), rounded up
	if amountOut == 0 {
		return new(big.Int).Set(sqrtPrice), nil
	}
	den := new(big.Int).Sub(liquidity, new(big.Int).Mul(bigU64(amountOut), sqrtPrice))
	if den.Sign() < 0 {
		return nil, ErrMathOverflow
	}
	p, err := mulDivU256(liquidity, sqrtPrice, den, roundUp)
	if err != nil {
		return nil, err
	}
	return checkU128(p)
}
