package domain

import "testing"

func TestPackByID_Photo10(t *testing.T) {
	p, ok := PackByID("photo_10")
	if !ok || p.Feature != FeaturePhotoImport || p.Amount != 10 || p.PriceUZS != 9000 {
		t.Errorf("photo_10: %+v %v", p, ok)
	}
}
