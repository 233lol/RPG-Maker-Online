package app

import "testing"

func TestNodeConfigExampleTOMLFileLoads(t *testing.T) {
	path := "../../node.example.toml"
	cfg, err := loadNodeAgentConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.NodeID != "node-1" || cfg.Token == "" || cfg.Listen == "" {
		t.Errorf("example node config = %+v", cfg)
	}
	if cfg.CacheMaxMB != 2048 || cfg.CacheTTLHours != 24 {
		t.Errorf("example node cache = max %d ttl %d", cfg.CacheMaxMB, cfg.CacheTTLHours)
	}
	if len(cfg.Roots) != 1 || cfg.Roots["games"] == "" {
		t.Errorf("example node roots = %v", cfg.Roots)
	}
}
