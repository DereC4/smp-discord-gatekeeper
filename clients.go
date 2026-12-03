package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var httpClient = &http.Client{Timeout: 10 * time.Second}

type mojangProfile struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func formatUUID(raw string) string {
	clean := strings.ReplaceAll(raw, "-", "")
	if len(clean) != 32 {
		return raw
	}
	return fmt.Sprintf("%s-%s-%s-%s-%s", clean[0:8], clean[8:12], clean[12:16], clean[16:20], clean[20:32])
}

func LookupMojangUUID(name string) (string, string, error) {
	// https://minecraft.wiki/w/Mojang_API#Query_player_UUID
	endpoint := "https://api.mojang.com/users/profiles/minecraft/" + url.PathEscape(name)
	resp, err := httpClient.Get(endpoint)
	// if error does in fact exist then print it out
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", "", fmt.Errorf("mojang lookup failed (%d) for %s", resp.StatusCode, name)
	}

	var p mojangProfile
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return "", "", err
	}
	return formatUUID(p.ID), p.Name, nil
}

func LookupMojangName(uuid string) (string, error) {
	// https://minecraft.wiki/w/Mojang_API#Query_player_profile
	clean := strings.ReplaceAll(uuid, "-", "")
	endpoint := "https://sessionserver.mojang.com/session/minecraft/profile/" + url.PathEscape(clean)
	resp, err := httpClient.Get(endpoint)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("mojang profile lookup failed (%d) for %s", resp.StatusCode, uuid)
	}

	var p mojangProfile
	if err := json.NewDecoder(resp.Body).Decode(&p); err != nil {
		return "", err
	}
	return p.Name, nil
}

type PelicanClient struct {
	BaseURL  string
	APIKey   string
	ServerID string
}

func (p *PelicanClient) SendCommand(cmd string) error {
	// https://pelican.dev/docs/api/client/servers/send-command
	endpoint := fmt.Sprintf("%s/api/client/servers/%s/command", strings.TrimRight(p.BaseURL, "/"), p.ServerID)
	payload, err := json.Marshal(map[string]string{"command": cmd})
	if err != nil {
		return err
	}

	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("pelican error (%d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
}
