package copilot

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/justinrush/q/internal/runner"
)

type modelDescriptor struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Efforts     []string `json:"supportedReasoningEfforts"`
}

func listModels(ctx context.Context, run runner.OS, bin string) ([]modelDescriptor, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	stream, err := run.StartStream(ctx, runner.Spec{
		Name: bin,
		Args: []string{"--headless", "--stdio"},
	})
	if err != nil {
		return nil, errors.New("could not start Copilot CLI for model discovery")
	}
	defer func() {
		_ = stream.Stop()
		_ = stream.Wait()
	}()

	const request = `{"jsonrpc":"2.0","id":1,"method":"models.list","params":{}}`
	_, err = fmt.Fprintf(stream.Stdin, "Content-Length: %d\r\n\r\n%s", len(request), request)
	if err != nil {
		return nil, errors.New("could not send Copilot model discovery request")
	}

	models, err := readModels(stream.Stdout)
	if ctx.Err() != nil {
		return nil, fmt.Errorf("Copilot model discovery: %w", ctx.Err())
	}
	return models, err
}

func readModels(stdout io.Reader) ([]modelDescriptor, error) {
	reader := bufio.NewReader(io.LimitReader(stdout, 8<<20))
	headers := textproto.NewReader(reader)
	for {
		header, err := headers.ReadMIMEHeader()
		if err != nil {
			return nil, errors.New("could not read Copilot model discovery response")
		}

		size, err := strconv.Atoi(header.Get("Content-Length"))
		if err != nil || size <= 0 || size > 4<<20 {
			return nil, errors.New("invalid Copilot model discovery response length")
		}

		body := make([]byte, size)
		_, err = io.ReadFull(reader, body)
		if err != nil {
			return nil, errors.New("incomplete Copilot model discovery response")
		}
		var response struct {
			ID     json.RawMessage
			Result *struct {
				Models []modelDescriptor
			}
			Error *struct {
				Code    int
				Message string
			}
		}
		err = json.Unmarshal(body, &response)
		if err != nil {
			return nil, errors.New("invalid Copilot model discovery response")
		}
		if string(response.ID) != "1" {
			continue
		}
		if response.Error != nil {
			if strings.Contains(response.Error.Message, "Not authenticated") {
				return nil, errors.New("sign in to Copilot CLI to discover models")
			}
			return nil, fmt.Errorf("Copilot models.list returned RPC error %d", response.Error.Code)
		}
		if response.Result == nil || response.Result.Models == nil {
			return nil, errors.New("Copilot model discovery response is missing the model list")
		}
		return response.Result.Models, nil
	}
}
