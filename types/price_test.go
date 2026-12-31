package types

import "testing"

func TestPrice(t *testing.T) {
	free, fee := 0.0, 0.5
	for want, base := range map[float64]*float64{0.001: nil, 0: &free, 0.5: &fee} {
		if got := (AgentConfig{CostModel: CostModel{BaseCallFee: base}}).Price(); got != want {
			t.Errorf("Price() = %v, want %v", got, want)
		}
	}
}
