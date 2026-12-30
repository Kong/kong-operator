// Package typed aliases the v7 typed API under the v6 module path.
//
// shortcut: only covers the symbols used by gateway-api v1.7.0's generated
// apply configuration; remove the replace when gateway-api imports v7 directly.
package typed

import v7 "sigs.k8s.io/structured-merge-diff/v7/typed"

type (
	Parser            = v7.Parser
	ParseableType     = v7.ParseableType
	TypedValue        = v7.TypedValue
	ValidationOptions = v7.ValidationOptions
	YAMLObject        = v7.YAMLObject
)

func NewParser(schema YAMLObject) (*Parser, error) {
	return v7.NewParser(schema)
}
