package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

type AIConfig struct {
	APIKey   string `json:"apiKey"`
	Endpoint string `json:"endpoint,omitempty"`
	Model    string `json:"model,omitempty"`
}

func loadAIConfig() (AIConfig, error) {
	path := os.Getenv("AI_CONFIG_PATH")
	explicit := path != ""
	if !explicit {
		path = "config/ai.local.json"
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) && !explicit {
		return AIConfig{}, nil
	}
	if err != nil {
		return AIConfig{}, fmt.Errorf("open AI configuration: %w", err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	var config AIConfig
	if err := decoder.Decode(&config); err != nil || decoder.Decode(new(any)) != io.EOF {
		return AIConfig{}, errors.New("AI configuration must be a single JSON object with apiKey and optional endpoint and model")
	}
	config.APIKey = strings.TrimSpace(config.APIKey)
	if config.APIKey == "" {
		return AIConfig{}, errors.New("AI configuration requires apiKey")
	}
	config.Model = strings.TrimSpace(config.Model)
	return config, nil
}
