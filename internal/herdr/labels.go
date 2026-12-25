package herdr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const listRequest = `{"jsonrpc":"2.0","id":0,"method":"terminal.list","params":{"all":true}}` + "\n"

type Record struct {
	Address   string            `json:"address"`
	Parent    string            `json:"parent"`
	CreatedMS int64             `json:"created_ms"`
	Labels    map[string]string `json:"labels"`
}

func TerminalRecords() (map[string]Record, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "hc", "connect")
	cmd.Stdin = strings.NewReader(listRequest)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("hc connect: %s", msg)
	}
	return parseTerminalRecords(stdout.Bytes())
}

func parseTerminalRecords(output []byte) (map[string]Record, error) {
	decoder := json.NewDecoder(bytes.NewReader(output))
	for decoder.More() {
		var message struct {
			ID     *int `json:"id"`
			Result *struct {
				Terminals []Record `json:"terminals"`
			} `json:"result"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := decoder.Decode(&message); err != nil {
			return nil, fmt.Errorf("hc connect: %w", err)
		}
		if message.ID == nil || *message.ID != 0 {
			continue
		}
		if message.Error != nil {
			return nil, fmt.Errorf("hc connect: %s", message.Error.Message)
		}
		if message.Result == nil || message.Result.Terminals == nil {
			break
		}
		records := make(map[string]Record, len(message.Result.Terminals))
		for _, t := range message.Result.Terminals {
			records[t.Address] = t
		}
		return records, nil
	}
	return nil, errors.New("hc connect: no terminal list in the response")
}
