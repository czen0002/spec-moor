package libopenapi

import (
	"encoding/json"
	"math/big"
	"slices"
	"strings"

	"github.com/pb33f/go-yaml"
	"github.com/pb33f/libopenapi/datamodel/high/base"
)

type numericBound struct {
	value     *big.Rat
	exclusive bool
}

type numericRegion struct {
	minimum, maximum numericBound
	step             *big.Rat
}

func repairNumber(value json.Number, parts []*base.Schema) (json.Number, error) {
	var region numericRegion
	for _, schema := range parts {
		if slices.Contains(schema.Type, "integer") && !slices.Contains(schema.Type, "number") {
			region.addMultiple(big.NewRat(1, 1))
		}
		if low := schema.GoLow(); low != nil {
			region.intersectMinimum(numericBound{value: authoredNumber(low.Minimum.ValueNode)})
			region.intersectMaximum(numericBound{value: authoredNumber(low.Maximum.ValueNode)})
			region.intersectMinimum(numberBound(low.Minimum.ValueNode, low.ExclusiveMinimum.ValueNode))
			region.intersectMaximum(numberBound(low.Maximum.ValueNode, low.ExclusiveMaximum.ValueNode))
			if step := authoredNumber(low.MultipleOf.ValueNode); step != nil && step.Sign() > 0 {
				region.addMultiple(step)
			}
		}
	}
	if n, ok := new(big.Rat).SetString(value.String()); ok && region.contains(n) {
		return value, nil
	}
	n := region.choose()
	if !region.contains(n) {
		return "", errGeneration
	}
	precision, _ := n.FloatPrec() // the arithmetic combines only terminating decimals
	return json.Number(n.FloatString(precision)), nil
}

func authoredNumber(node *yaml.Node) *big.Rat {
	for node != nil && node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	if node == nil || node.Kind != yaml.ScalarNode ||
		node.Tag != "" && node.ShortTag() != "!!int" && node.ShortTag() != "!!float" {
		return nil
	}
	text := strings.ReplaceAll(node.Value, "_", "")
	number, _ := new(big.Rat).SetString(text)
	return number
}

func numberBound(inclusive, exclusive *yaml.Node) numericBound {
	if value := authoredNumber(exclusive); value != nil {
		return numericBound{value: value, exclusive: true}
	}
	value := authoredNumber(inclusive)
	var excluded bool
	if exclusive != nil && exclusive.ShortTag() == "!!bool" {
		_ = exclusive.Decode(&excluded)
	}
	return numericBound{value: value, exclusive: excluded}
}

func (r *numericRegion) intersectMinimum(bound numericBound) {
	if bound.value == nil {
		return
	}
	if r.minimum.value == nil || bound.value.Cmp(r.minimum.value) > 0 {
		r.minimum = bound
	} else if bound.value.Cmp(r.minimum.value) == 0 {
		r.minimum.exclusive = r.minimum.exclusive || bound.exclusive
	}
}

func (r *numericRegion) intersectMaximum(bound numericBound) {
	if bound.value == nil {
		return
	}
	if r.maximum.value == nil || bound.value.Cmp(r.maximum.value) < 0 {
		r.maximum = bound
	} else if bound.value.Cmp(r.maximum.value) == 0 {
		r.maximum.exclusive = r.maximum.exclusive || bound.exclusive
	}
}

// For reduced rational multiples the common step has the least common multiple
// of the numerators over the greatest common divisor of the denominators.
func (r *numericRegion) addMultiple(step *big.Rat) {
	if r.step == nil {
		r.step = step
		return
	}
	a, b := r.step.Num(), step.Num()
	gcd := new(big.Int).GCD(nil, nil, a, b)
	numerator := new(big.Int).Quo(new(big.Int).Mul(a, b), gcd)
	denominator := new(big.Int).GCD(nil, nil, r.step.Denom(), step.Denom())
	r.step = new(big.Rat).SetFrac(numerator, denominator)
}

func (r numericRegion) below(n *big.Rat) bool {
	if r.minimum.value == nil {
		return false
	}
	comparison := n.Cmp(r.minimum.value)
	return comparison < 0 || comparison == 0 && r.minimum.exclusive
}

func (r numericRegion) above(n *big.Rat) bool {
	if r.maximum.value == nil {
		return false
	}
	comparison := n.Cmp(r.maximum.value)
	return comparison > 0 || comparison == 0 && r.maximum.exclusive
}

func (r numericRegion) contains(n *big.Rat) bool {
	return !r.below(n) && !r.above(n) && (r.step == nil || new(big.Rat).Quo(n, r.step).IsInt())
}

func (r numericRegion) choose() *big.Rat {
	zero := new(big.Rat)
	switch {
	case r.below(zero):
		return r.closest(r.minimum, true, r.maximum.value)
	case r.above(zero):
		return r.closest(r.maximum, false, r.minimum.value)
	default:
		return zero
	}
}

func (r numericRegion) closest(bound numericBound, lower bool, other *big.Rat) *big.Rat {
	if r.step == nil {
		if !bound.exclusive {
			return bound.value
		}
		if other != nil {
			return new(big.Rat).Quo(new(big.Rat).Add(bound.value, other), big.NewRat(2, 1))
		}
		if lower {
			return new(big.Rat).Add(bound.value, big.NewRat(1, 1))
		}
		return new(big.Rat).Sub(bound.value, big.NewRat(1, 1))
	}
	ratio := new(big.Rat).Quo(bound.value, r.step)
	quotient := new(big.Int).Div(ratio.Num(), ratio.Denom()) // floor, including below zero
	switch {
	case lower && (!ratio.IsInt() || bound.exclusive):
		quotient.Add(quotient, big.NewInt(1))
	case !lower && ratio.IsInt() && bound.exclusive:
		quotient.Sub(quotient, big.NewInt(1))
	}
	return new(big.Rat).Mul(new(big.Rat).SetInt(quotient), r.step)
}
