package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"k8s.io/apimachinery/pkg/api/resource"
)

var (
	_ basetypes.StringTypable                    = quantityType{}
	_ basetypes.StringValuableWithSemanticEquals = quantityValue{}
)

type quantityType struct {
	basetypes.StringType
}

func (t quantityType) Equal(other attr.Type) bool {
	_, ok := other.(quantityType)
	return ok
}

func (t quantityType) String() string {
	return "provider.quantityType"
}

func (t quantityType) ValueFromString(_ context.Context, value basetypes.StringValue) (basetypes.StringValuable, diag.Diagnostics) {
	return quantityValue{StringValue: value}, nil
}

func (t quantityType) ValueFromTerraform(ctx context.Context, value tftypes.Value) (attr.Value, error) {
	attrValue, err := t.StringType.ValueFromTerraform(ctx, value)
	if err != nil {
		return nil, err
	}

	stringValue, ok := attrValue.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected string value type %T", attrValue)
	}

	result, diags := t.ValueFromString(ctx, stringValue)
	if diags.HasError() {
		return nil, fmt.Errorf("convert quantity value: %v", diags)
	}
	return result, nil
}

func (t quantityType) ValueType(context.Context) attr.Value {
	return quantityValue{}
}

type quantityValue struct {
	basetypes.StringValue
}

func (v quantityValue) Equal(other attr.Value) bool {
	otherQuantity, ok := other.(quantityValue)
	return ok && v.StringValue.Equal(otherQuantity.StringValue)
}

func (v quantityValue) Type(context.Context) attr.Type {
	return quantityType{}
}

func (v quantityValue) StringSemanticEquals(ctx context.Context, other basetypes.StringValuable) (bool, diag.Diagnostics) {
	otherValue, diags := other.ToStringValue(ctx)
	if diags.HasError() {
		return false, diags
	}
	if v.IsNull() || v.IsUnknown() || otherValue.IsNull() || otherValue.IsUnknown() {
		return false, nil
	}

	left, err := resource.ParseQuantity(v.ValueString())
	if err != nil {
		return false, nil
	}
	right, err := resource.ParseQuantity(otherValue.ValueString())
	if err != nil {
		return false, nil
	}
	return left.Cmp(right) == 0, nil
}

func quantityStringValue(value string) quantityValue {
	return quantityValue{StringValue: basetypes.NewStringValue(value)}
}

func quantityStringNull() quantityValue {
	return quantityValue{StringValue: basetypes.NewStringNull()}
}
