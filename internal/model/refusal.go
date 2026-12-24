package model

import "errors"

// ErrRefused marks an error that is the caller's to fix: its text is written for the caller and is shown to them.
// An error that carries a cause -- a database, network or decoding failure -- is never marked.
var ErrRefused = errors.New("refused")

type refused struct{ error }

func (r refused) Unwrap() error        { return r.error }
func (r refused) Is(target error) bool { return target == ErrRefused }

// Refused marks err as a refusal of the caller's input. Its text and what it already matches are unchanged.
func Refused(err error) error { return refused{err} }
