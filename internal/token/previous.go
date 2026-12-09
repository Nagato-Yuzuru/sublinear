package token

//go:generate go tool go-enum --marshal --values

// Previous says what became of the token a rotation replaced: there was
// none, it was valid and has been revoked, or Linear no longer accepted it —
// the usual state of a token being replaced after it expired.
//
// ENUM(none, revoked, invalid)
type Previous int
