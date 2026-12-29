package config

import "testing"

func TestLoad(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("API_TOKENS", "agent:0123456789abcdef, port:fedcba9876543210")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Tokens) != 2 || c.Tokens["fedcba9876543210"] != "port" || !c.CacheEnabled {
		t.Errorf("configuration inattendue : %+v", c)
	}
}

func TestLoadRefuse(t *testing.T) {
	good := map[string]string{"DATABASE_URL": "postgres://x", "API_TOKENS": "agent:0123456789abcdef"}
	for name, change := range map[string][2]string{
		"base absente":     {"DATABASE_URL", ""},
		"jeton absent":     {"API_TOKENS", ""},
		"jeton trop court": {"API_TOKENS", "agent:court"},
		"nombre incorrect": {"DATABASE_CONNS", "beaucoup"},
	} {
		t.Run(name, func(t *testing.T) {
			for k, v := range good {
				t.Setenv(k, v)
			}
			t.Setenv(change[0], change[1])
			if _, err := Load(); err == nil {
				t.Error("erreur attendue")
			}
		})
	}
}
