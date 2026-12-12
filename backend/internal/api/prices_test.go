package api

import (
	"testing"

	"apiunit/internal/model"
)

// TestValidatePrices 验证价格必须是有限且合理的数值，避免成本溢出为 +Inf。
func TestValidatePrices(t *testing.T) {
	if err := validatePrices(&model.Price{Pattern: "gpt", InputPerM: 1}); err != nil {
		t.Fatalf("正常价格被拒绝: %v", err)
	}
	if err := validatePrices(&model.Price{Pattern: "gpt", InputPerM: 1e308}); err == nil {
		t.Fatal("极端价格应被拒绝")
	}
	if err := validatePrices(&model.Price{Pattern: "", InputPerM: 1}); err == nil {
		t.Fatal("空模式应被拒绝")
	}
	if err := validatePrices(&model.Price{Pattern: "gpt", OutputPerM: -1}); err == nil {
		t.Fatal("负数价格应被拒绝")
	}
}
