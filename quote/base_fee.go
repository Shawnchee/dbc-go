package quote

import (
	"fmt"
	"math/big"

	dbc "github.com/MeteoraAg/dbc-go/clients/go"
)

// baseFeeMode values (state/config.rs BaseFeeMode).
const (
	baseFeeSchedulerLinear      = 0
	baseFeeSchedulerExponential = 1
	baseFeeRateLimiter          = 2
)

// baseFee ports base_fee/mod.rs BaseFeeHandler for the three base fee modes.
type baseFee interface {
	// numeratorFromIncluded prices a fee-inclusive amount (exact-in and partial-fill input).
	numeratorFromIncluded(currentPoint, activationPoint uint64, dir tradeDirection, included uint64) (uint64, error)
	// numeratorFromExcluded prices a fee-exclusive amount (exact-out, partial-fill remainder).
	numeratorFromExcluded(currentPoint, activationPoint uint64, dir tradeDirection, excluded uint64) (uint64, error)
	// minNumerator is the fee for a creator's first swap.
	minNumerator() (uint64, error)
}

// newBaseFee reads BaseFeeConfig; the factor meaning depends on the mode (config.rs BaseFeeConfig).
func newBaseFee(c dbc.BaseFeeConfig) (baseFee, error) {
	switch c.BaseFeeMode {
	case baseFeeSchedulerLinear, baseFeeSchedulerExponential:
		return feeScheduler{
			cliffFeeNumerator: c.CliffFeeNumerator,
			numberOfPeriod:    c.FirstFactor,
			periodFrequency:   c.SecondFactor,
			reductionFactor:   c.ThirdFactor,
			exponential:       c.BaseFeeMode == baseFeeSchedulerExponential,
		}, nil
	case baseFeeRateLimiter:
		return rateLimiter{
			cliffFeeNumerator:  c.CliffFeeNumerator,
			feeIncrementBps:    c.FirstFactor,
			maxLimiterDuration: c.SecondFactor,
			referenceAmount:    c.ThirdFactor,
		}, nil
	}
	return nil, ErrInvalidPool
}

// feeScheduler ports base_fee/fee_scheduler.rs. The fee falls once per period after activation:
// linear: cliff - period * reduction; exponential: cliff * (1 - reduction/10_000)^period.
type feeScheduler struct {
	cliffFeeNumerator uint64
	numberOfPeriod    uint16
	periodFrequency   uint64
	reductionFactor   uint64
	exponential       bool
}

func (s feeScheduler) numeratorByPeriod(period uint64) (uint64, error) {
	period = min(period, uint64(s.numberOfPeriod))
	if !s.exponential {
		r, err := mulU64(s.reductionFactor, period)
		if err != nil {
			return 0, err
		}
		return subU64(s.cliffFeeNumerator, r)
	}
	return feeInPeriod(s.cliffFeeNumerator, s.reductionFactor, uint16(period))
}

func (s feeScheduler) numerator(currentPoint, activationPoint uint64) (uint64, error) {
	if s.periodFrequency == 0 {
		return s.cliffFeeNumerator, nil
	}
	elapsed, err := subU64(currentPoint, activationPoint)
	if err != nil {
		return 0, fmt.Errorf("%w: current point %d is before activation point %d", err, currentPoint, activationPoint)
	}
	return s.numeratorByPeriod(elapsed / s.periodFrequency)
}

func (s feeScheduler) numeratorFromIncluded(cur, act uint64, _ tradeDirection, _ uint64) (uint64, error) {
	return s.numerator(cur, act)
}

func (s feeScheduler) numeratorFromExcluded(cur, act uint64, _ tradeDirection, _ uint64) (uint64, error) {
	return s.numerator(cur, act)
}

func (s feeScheduler) minNumerator() (uint64, error) {
	return s.numeratorByPeriod(uint64(s.numberOfPeriod))
}

// feeInPeriod ports math/fee_math.rs get_fee_in_period: cliff * (1 - reduction/10_000)^period in Q64.64.
func feeInPeriod(cliff, reduction uint64, period uint16) (uint64, error) {
	bps := new(big.Int).Quo(new(big.Int).Lsh(bigU64(reduction), 64), big.NewInt(basisPointMax))
	base := new(big.Int).Sub(oneQ64, bps)
	if base.Sign() < 0 {
		return 0, ErrMathOverflow
	}
	p, err := powQ64(base, uint32(period))
	if err != nil {
		return 0, err
	}
	prod, err := checkU128(p.Mul(p, bigU64(cliff)))
	if err != nil {
		return 0, err
	}
	return toU64(prod.Rsh(prod, 64))
}

// powQ64 ports math/fee_math.rs pow step for step; its truncating shifts decide the fee.
func powQ64(base *big.Int, exp uint32) (*big.Int, error) {
	const maxExponential = 0x80000 // fee_math.rs MAX_EXPONENTIAL
	if exp == 0 {
		return new(big.Int).Set(oneQ64), nil
	}
	if exp >= maxExponential {
		return nil, ErrMathOverflow
	}
	squared := new(big.Int).Set(base)
	result := new(big.Int).Set(oneQ64)
	invert := false
	// A base >= 1 would overflow when squared, so work with 1/base and invert at the end.
	if squared.Cmp(result) >= 0 {
		squared.Quo(maxU128, squared)
		invert = true
	}
	mulShr := func(a, b *big.Int) (*big.Int, error) {
		p, err := checkU128(new(big.Int).Mul(a, b))
		if err != nil {
			return nil, err
		}
		return p.Rsh(p, 64), nil
	}
	var err error
	for bit := 0; bit < 19; bit++ {
		if bit > 0 {
			if squared, err = mulShr(squared, squared); err != nil {
				return nil, err
			}
		}
		if exp&(1<<bit) != 0 {
			if result, err = mulShr(result, squared); err != nil {
				return nil, err
			}
		}
	}
	if result.Sign() == 0 {
		return nil, ErrMathOverflow
	}
	if invert {
		result.Quo(maxU128, result)
	}
	return result, nil
}

// rateLimiter ports base_fee/fee_rate_limiter.rs. While active on a buy, each
// reference_amount slice pays fee_increment_bps more than the last, up to 99%.
type rateLimiter struct {
	cliffFeeNumerator  uint64
	feeIncrementBps    uint16
	maxLimiterDuration uint64
	referenceAmount    uint64
}

func (r rateLimiter) isApplied(currentPoint, activationPoint uint64, dir tradeDirection) bool {
	if r.referenceAmount == 0 && r.maxLimiterDuration == 0 && r.feeIncrementBps == 0 {
		return false
	}
	if dir == baseToQuote {
		return false
	}
	// u128 in the program, so the sum cannot overflow.
	last := new(big.Int).Add(bigU64(activationPoint), bigU64(r.maxLimiterDuration))
	return bigU64(currentPoint).Cmp(last) <= 0
}

func (r rateLimiter) numeratorFromIncluded(cur, act uint64, dir tradeDirection, included uint64) (uint64, error) {
	if !r.isApplied(cur, act, dir) {
		return r.cliffFeeNumerator, nil
	}
	return r.feeNumeratorFromIncluded(included)
}

func (r rateLimiter) numeratorFromExcluded(cur, act uint64, dir tradeDirection, excluded uint64) (uint64, error) {
	if !r.isApplied(cur, act, dir) {
		return r.cliffFeeNumerator, nil
	}
	return r.feeNumeratorFromExcluded(excluded)
}

func (r rateLimiter) minNumerator() (uint64, error) { return r.cliffFeeNumerator, nil }

// feeIncrementNumerator converts the bps step to a numerator (params/fee_parameters.rs to_numerator).
func (r rateLimiter) feeIncrementNumerator() uint64 {
	return uint64(r.feeIncrementBps) * feeDenominator / basisPointMax
}

// maxIndex is the number of slices before the fee reaches 99%.
func (r rateLimiter) maxIndex() (uint64, error) {
	delta, err := subU64(maxFeeNumerator, r.cliffFeeNumerator)
	if err != nil {
		return 0, err
	}
	inc := r.feeIncrementNumerator()
	if inc == 0 {
		return 0, ErrMathOverflow
	}
	return delta / inc, nil
}

// feeNumeratorFromIncluded sums the per-slice fees for an input, then converts the total
// back to one numerator. With x0 = reference, c = cliff, i = increment and
// input = x0 + a*x0 + b: fee = x0*(c + c*a + i*a*(a+1)/2) + b*(c + i*(a+1)).
func (r rateLimiter) feeNumeratorFromIncluded(input uint64) (uint64, error) {
	if input <= r.referenceAmount {
		return r.cliffFeeNumerator, nil
	}
	if r.referenceAmount == 0 {
		return 0, ErrMathOverflow
	}
	mi, err := r.maxIndex()
	if err != nil {
		return 0, err
	}
	rest := input - r.referenceAmount
	a := bigU64(rest / r.referenceAmount)
	b := bigU64(rest % r.referenceAmount)
	c := bigU64(r.cliffFeeNumerator)
	i := bigU64(r.feeIncrementNumerator())
	x0 := bigU64(r.referenceAmount)
	maxIdx := bigU64(mi)
	one, two := big.NewInt(1), big.NewInt(2)

	// sumTo(n) = c + c*n + i*n*(n+1)/2, evaluated left to right as in the program.
	sumTo := func(n *big.Int) *big.Int {
		t := new(big.Int).Mul(i, n)
		t.Mul(t, new(big.Int).Add(n, one))
		t.Quo(t, two)
		return t.Add(t, new(big.Int).Add(c, new(big.Int).Mul(c, n)))
	}
	var feeNum *big.Int
	if a.Cmp(maxIdx) < 0 {
		next := new(big.Int).Add(c, new(big.Int).Mul(i, new(big.Int).Add(a, one)))
		feeNum = new(big.Int).Add(new(big.Int).Mul(x0, sumTo(a)), new(big.Int).Mul(b, next))
	} else {
		// Slices past maxIndex pay the 99% cap.
		left := new(big.Int).Add(new(big.Int).Mul(new(big.Int).Sub(a, maxIdx), x0), b)
		feeNum = new(big.Int).Add(new(big.Int).Mul(x0, sumTo(maxIdx)), left.Mul(left, big.NewInt(maxFeeNumerator)))
	}
	fee, err := toU64(divRound(feeNum, big.NewInt(feeDenominator), roundUp))
	if err != nil {
		return 0, err
	}
	return mulDivU64(fee, feeDenominator, input, roundUp)
}

func (r rateLimiter) excludedFeeAmount(included uint64) (uint64, error) {
	n, err := r.feeNumeratorFromIncluded(included)
	if err != nil {
		return 0, err
	}
	ex, _, err := excludedFeeAmount(n, included)
	return ex, err
}

// checkedAmounts returns the input that reaches maxIndex, its fee-excluded amount, and
// whether that input overflowed u64 (fee_rate_limiter.rs get_checked_amounts).
func (r rateLimiter) checkedAmounts() (excluded, included uint64, overflow bool, err error) {
	mi, err := r.maxIndex()
	if err != nil {
		return 0, 0, false, err
	}
	in := new(big.Int).Mul(new(big.Int).Add(bigU64(mi), big.NewInt(1)), bigU64(r.referenceAmount))
	if in.Cmp(maxU64) <= 0 {
		included = in.Uint64()
		excluded, err = r.excludedFeeAmount(included)
		return excluded, included, false, err
	}
	excluded, err = r.excludedFeeAmount(^uint64(0))
	return excluded, ^uint64(0), true, err
}

// feeNumeratorFromExcluded solves i*in^2 - y*in + z = 0 for the input, then prices the
// remainder at the next slice's fee. Rounding can differ from exact-in, as on chain.
func (r rateLimiter) feeNumeratorFromExcluded(ex uint64) (uint64, error) {
	exRef, err := r.excludedFeeAmount(r.referenceAmount)
	if err != nil {
		return 0, err
	}
	if ex <= exRef {
		return r.cliffFeeNumerator, nil
	}
	cex, cinc, overflow, err := r.checkedAmounts()
	if err != nil {
		return 0, err
	}
	if ex == cex {
		return r.feeNumeratorFromIncluded(cinc)
	}

	var included uint64
	if ex < cex {
		i := bigU64(r.feeIncrementNumerator())
		x0 := bigU64(r.referenceAmount)
		d := big.NewInt(feeDenominator)
		c := bigU64(r.cliffFeeNumerator)
		two, four := big.NewInt(2), big.NewInt(4)

		// y = 2*d*x0 + i*x0 - 2*c*x0, z = 2*ex*d*x0
		y := new(big.Int).Mul(new(big.Int).Mul(two, d), x0)
		y.Add(y, new(big.Int).Mul(i, x0))
		y.Sub(y, new(big.Int).Mul(new(big.Int).Mul(two, c), x0))
		z := new(big.Int).Mul(new(big.Int).Mul(new(big.Int).Mul(two, bigU64(ex)), d), x0)

		disc := new(big.Int).Sub(new(big.Int).Mul(y, y), new(big.Int).Mul(new(big.Int).Mul(four, i), z))
		if disc.Sign() < 0 {
			// The program's U256 would wrap or divide by zero here; refuse rather than guess.
			return 0, ErrMathOverflow
		}
		first := new(big.Int).Sub(y, new(big.Int).Sqrt(disc))
		first.Quo(first, new(big.Int).Mul(two, i))
		aPlusOne := new(big.Int).Quo(first, x0)

		firstIn, err := toU64(first)
		if err != nil {
			return 0, err
		}
		firstEx, err := r.excludedFeeAmount(firstIn)
		if err != nil {
			return 0, err
		}
		restEx, err := subU64(ex, firstEx)
		if err != nil {
			return 0, err
		}
		restNum, err := toU64(new(big.Int).Add(c, new(big.Int).Mul(i, aPlusOne)))
		if err != nil {
			return 0, err
		}
		restIn, _, err := includedFeeAmount(restNum, restEx)
		if err != nil {
			return 0, err
		}
		if included, err = toU64(new(big.Int).Add(first, bigU64(restIn))); err != nil {
			return 0, err
		}
	} else {
		if overflow {
			return 0, ErrMathOverflow
		}
		restIn, _, err := includedFeeAmount(maxFeeNumerator, ex-cex)
		if err != nil {
			return 0, err
		}
		if included, err = addU64(restIn, cinc); err != nil {
			return 0, err
		}
	}

	fee, err := subU64(included, ex)
	if err != nil {
		return 0, err
	}
	n, err := mulDivU64(fee, feeDenominator, included, roundUp)
	if err != nil {
		return 0, err
	}
	if n < r.cliffFeeNumerator {
		return 0, ErrUndetermined
	}
	return n, nil
}
