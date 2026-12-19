package config

import "sync"

type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
}

type ConfigManager struct {
	mu  sync.RWMutex
	cfg SMTPConfig
}

func NewConfigManager() *ConfigManager {
	return &ConfigManager{}
}

func (cm *ConfigManager) Update(cfg SMTPConfig) {
	cm.mu.Lock()
	defer cm.mu.Unlock()
	cm.cfg = cfg
}

func (cm *ConfigManager) Get() SMTPConfig {
	cm.mu.RLock()
	defer cm.mu.RUnlock()
	return cm.cfg
}

func (cm *ConfigManager) Clear() {
	cm.Update(SMTPConfig{})
}
