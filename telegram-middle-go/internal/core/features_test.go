package core

import "testing"

func TestFeatureFlagsTrxOnly(t *testing.T) {
	f := FeaturesTrxOnly()
	if !f.Enabled(FeatureTrx) {
		t.Fatal("trx should be on")
	}
	for _, id := range []string{FeatureQuery, FeatureAskOrder, FeaturePayoutReceipt, FeatureRate, FeatureFee, FeatureChannel, FeatureProcessSelf} {
		if f.Enabled(id) {
			t.Fatalf("%s should be off", id)
		}
	}
	if f.Enabled("unknown") {
		t.Fatal("unknown should be off")
	}
}

func TestFeatureFlagsAllOn(t *testing.T) {
	f := FeaturesAllOn()
	for _, id := range FeatureIDs {
		if !f.Enabled(id) {
			t.Fatalf("%s should be on", id)
		}
	}
}

func TestFeatureFlagsApplyMap(t *testing.T) {
	f := FeaturesTrxOnly()
	ok, unknown := f.ApplyMap(map[string]bool{FeatureQuery: true, FeatureFee: true})
	if !ok || unknown != "" {
		t.Fatalf("ApplyMap failed: ok=%v unknown=%q", ok, unknown)
	}
	if !f.Query || !f.Fee || !f.Trx {
		t.Fatalf("flags=%+v", f)
	}
	ok, unknown = f.ApplyMap(map[string]bool{"nope": true})
	if ok || unknown != "nope" {
		t.Fatalf("want unknown nope, got ok=%v unknown=%q", ok, unknown)
	}
}
