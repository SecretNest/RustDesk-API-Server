package config

import "testing"

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaults(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{Listen: ":21114", DataDir: "/data", AdminUsername: "admin"}
	if c != want {
		t.Fatalf("defaults = %+v, want %+v", c, want)
	}
}

func TestOverrides(t *testing.T) {
	c, err := Load(env(map[string]string{
		"RDAPI_LISTEN": "127.0.0.1:8080", "RDAPI_DATA_DIR": "/var/lib/rdapi",
		"RDAPI_ADMIN_USERNAME": "root", "RDAPI_ADMIN_PASSWORD": "s3cretpass", "RDAPI_MAX_PEERS_PER_AB": "500",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{Listen: "127.0.0.1:8080", DataDir: "/var/lib/rdapi", AdminUsername: "root", AdminPassword: "s3cretpass", MaxPeersPerAB: 500}
	if c != want {
		t.Fatalf("config = %+v, want %+v", c, want)
	}
}

func TestInvalidValues(t *testing.T) {
	for _, bad := range []map[string]string{
		{"RDAPI_MAX_PEERS_PER_AB": "many"},
		{"RDAPI_MAX_PEERS_PER_AB": "-1"},
		{"RDAPI_LISTEN": "no-port"},
	} {
		if _, err := Load(env(bad)); err == nil {
			t.Errorf("Load(%v) succeeded, want an error", bad)
		}
	}
}
