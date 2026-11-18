package service

import (
	"errors"
	"testing"

	"github.com/tutic/itiao-mall/services/api/internal/domain"
)

func TestMergeOrderDeliveryTypeRejectsMixedCheckout(t *testing.T) {
	cases := []struct {
		name    string
		current string
		next    string
		want    string
		wantErr bool
	}{
		{"first physical item", "", DeliveryPhysical, DeliveryPhysical, false},
		{"first digital item", "", DeliveryDigital, DeliveryDigital, false},
		{"same type remains valid", DeliveryDigital, DeliveryDigital, DeliveryDigital, false},
		{"mixed physical and digital is rejected", DeliveryPhysical, DeliveryDigital, "", true},
		{"unknown type is rejected", "", "EXECUTABLE", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := mergeOrderDeliveryType(tc.current, tc.next)
			if tc.wantErr {
				if !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("error = %v, want ErrConflict", err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("mergeOrderDeliveryType() = %q, %v; want %q, nil", got, err, tc.want)
			}
		})
	}
}
