package chatbadges

import "testing"

func TestBadgeSourceAndIDValidation(t *testing.T) {
	id := "e33d2521-c8ec-4e1a-a326-6f5c00fea0e0"
	good := "https://static-cdn.jtvnw.net/badges/v1/" + id + "/2"
	if ParseBadgeID(good) != id || !ValidAssetID(id) || !ValidNameVersion("moderator", "1") {
		t.Fatal("valid official Twitch badge was rejected")
	}
	for _, bad := range []string{
		"https://static-cdn.jtvnw.net.evil.test/badges/v1/" + id + "/2",
		"http://static-cdn.jtvnw.net/badges/v1/" + id + "/2",
		"https://static-cdn.jtvnw.net/badges/v1/" + id + "/2?redirect=evil",
	} {
		if ParseBadgeID(bad) != "" {
			t.Fatalf("accepted noncanonical badge URL %q", bad)
		}
	}
	if ValidAssetID("../hidden") || ValidNameVersion("<script>", "1") {
		t.Fatal("unsafe Twitch badge metadata accepted")
	}
}

func TestHelixParserRejectsForeignArtwork(t *testing.T) {
	data := []byte(`{"data":[{"set_id":"vip","versions":[{"id":"1","image_url_2x":"https://static-cdn.jtvnw.net/badges/v1/e33d2521-c8ec-4e1a-a326-6f5c00fea0e0/2"},{"id":"2","image_url_2x":"https://other.example/evil.svg"}]}]}`)
	assets, err := ParseHelixSets(data, "channel")
	if err != nil || len(assets) != 1 || assets[0].Scope != "channel" {
		t.Fatalf("unsafe badge was not filtered: %+v, err=%v", assets, err)
	}
	if _, err := ParseHelixSets([]byte(`{"error":"invalid"}`), "global"); err == nil {
		t.Fatal("upstream error treated as valid empty badge catalog")
	}
}
