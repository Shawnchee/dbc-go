package quote

import "errors"

// Errors named after the program errors they mirror (programs/dynamic-bonding-curve/src/error.rs).
var (
	// ErrAmountIsZero: the swap amount is zero.
	ErrAmountIsZero = errors.New("dbc quote: amount is zero")
	// ErrPoolIsCompleted: the pool has reached its migration threshold and no longer trades.
	ErrPoolIsCompleted = errors.New("dbc quote: pool is completed")
	// ErrInsufficientLiquidity: the curve cannot fill the swap.
	ErrInsufficientLiquidity = errors.New("dbc quote: insufficient liquidity in the bonding curve")
	// ErrAmountLeftIsNotZero: an exact-out buy asks for more base than the curve holds.
	ErrAmountLeftIsNotZero = errors.New("dbc quote: amount left is not zero")
	// ErrExceededInputAmount: a partial fill would charge more than the given input.
	ErrExceededInputAmount = errors.New("dbc quote: exceeded input amount")
	// ErrMathOverflow: an intermediate value overflows, underflows or divides by zero, as it would on chain.
	ErrMathOverflow = errors.New("dbc quote: math overflow")
	// ErrUndetermined: the rate limiter's fee sanity check failed, as it would on chain.
	ErrUndetermined = errors.New("dbc quote: undetermined error")
	// ErrInvalidPool: the pool or config holds a value the program rejects, such as an unknown fee mode.
	ErrInvalidPool = errors.New("dbc quote: invalid pool or config")
	// ErrInvalidParams: the quote parameters are invalid.
	ErrInvalidParams = errors.New("dbc quote: invalid parameters")
	// ErrUnsupported: the swap needs something this quote does not compute, such as a transfer fee.
	ErrUnsupported = errors.New("dbc quote: unsupported")
)
