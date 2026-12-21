package poller

import (
	"errors"
	"io"

	restserver "github.com/leehosanganson/factory/internal/server"
)

const tokenLimit = 4096

func loadToken(path string) (string, error) {
	file, info, err := restserver.OpenSecretFile(path)
	if errors.Is(err, restserver.ErrUnsafeSecretFile) {
		return "", errors.New("GitHub token file must be private and owner-readable, or a read-only root-owned file such as a Kubernetes Secret")
	}
	if err != nil {
		return "", errors.New("GitHub token file is unavailable")
	}
	defer file.Close()
	if info.Size() > tokenLimit {
		return "", errors.New("GitHub token file must be private and owner-readable, or a read-only root-owned file such as a Kubernetes Secret")
	}
	data, err := io.ReadAll(io.LimitReader(file, tokenLimit+1))
	if err != nil || len(data) > tokenLimit {
		return "", errors.New("GitHub token file is invalid")
	}
	if len(data) > 0 && data[len(data)-1] == '\n' {
		data = data[:len(data)-1]
		if len(data) > 0 && data[len(data)-1] == '\r' {
			data = data[:len(data)-1]
		}
	}
	for _, value := range data {
		if value <= 0x20 || value == 0x7f {
			return "", errors.New("GitHub token file must contain one token")
		}
	}
	if len(data) == 0 {
		return "", errors.New("GitHub token file must contain one token")
	}
	return string(data), nil
}
