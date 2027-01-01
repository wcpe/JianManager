package gitopsconfig

import "testing"

func TestPromotionRetainsTargetSpecificFields(t *testing.T) {
	test := "bind='test'\nshow-max-players=100"
	prod := "bind='prod'\nshow-max-players=300"
	next := "bind='test'\nshow-max-players=200"
	if !SamePromotion(Velocity, test, next, prod, "bind='prod'\nshow-max-players=200") {
		t.Fatal("same edit blocked")
	}
	for _, body := range []string{next, prod, "bind='prod'\nshow-max-players=250", "bind='prod'\nshow-max-players=200\nextra=true", "invalid"} {
		if SamePromotion(Velocity, test, next, prod, body) {
			t.Fatal("unexpected production edits accepted")
		}
	}
	if !SamePromotion("config/settings.yml", "ui: {size: 3}", "ui: {size: 4}", "ui: {size: 2}", "ui: {size: 4}") {
		t.Fatal("nested edit blocked")
	}
	if SamePromotion("config/settings.yml", "ui: {size: 3}", "ui: {size: 4}", "ui: {size: 2}", "ui: {size: '4'}") {
		t.Fatal("type changed")
	}
	if SamePromotion(Properties, "server-port=1", "server-port=2", "server-port=3", "server-port=2") {
		t.Fatal("protected setting changed")
	}
}
