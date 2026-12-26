package restserver

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/leehosanganson/factory/internal/filestore"
)

var errFileStoreSchema = errors.New("invalid file_store settings")

type FileStoreConfig struct {
	Kind                string `json:"kind"`
	Path                string `json:"path,omitempty"`
	Endpoint            string `json:"endpoint,omitempty"`
	Region              string `json:"region,omitempty"`
	Bucket              string `json:"bucket,omitempty"`
	Prefix              string `json:"prefix,omitempty"`
	AccessKeyIDFile     string `json:"access_key_id_file,omitempty"`
	SecretAccessKeyFile string `json:"secret_access_key_file,omitempty"`
	CAFile              string `json:"ca_file,omitempty"`
	AllowHTTP           bool   `json:"allow_http,omitempty"`
}

func (f FileStoreConfig) s3() filestore.S3Config {
	return filestore.S3Config{Endpoint: f.Endpoint, Region: f.Region, Bucket: f.Bucket, Prefix: f.Prefix, CAFile: f.CAFile, AllowHTTP: f.AllowHTTP}
}
func (c Config) validateFileStore() error {
	f := c.FileStore
	if f == nil {
		return nil
	}
	absolute := func(p string) bool {
		return filepath.IsAbs(p) && !strings.ContainsRune(p, 0) && filepath.Clean(p) != "/"
	}
	switch f.Kind {
	case "folder":
		if !absolute(f.Path) {
			return errors.New("file_store.path must name an absolute folder other than root")
		}
		if f.s3() != (filestore.S3Config{}) || f.AccessKeyIDFile != "" || f.SecretAccessKeyFile != "" {
			return errFileStoreSchema
		}
		return nil
	case "s3":
		if c.Persistence.Backend == PersistenceBackendMemory {
			return errors.New("file_store.kind s3 requires durable persistence")
		}
		if f.Path != "" {
			return errors.New("file_store.path requires folder")
		}
		if !absolute(f.AccessKeyIDFile) {
			return errors.New("file_store.access_key_id_file must be absolute")
		}
		if !absolute(f.SecretAccessKeyFile) {
			return errors.New("file_store.secret_access_key_file must be absolute")
		}
		if f.CAFile != "" && !absolute(f.CAFile) {
			return errors.New("file_store.ca_file must be absolute")
		}
		return f.s3().Validate()
	default:
		return errors.New("file_store.kind must be folder or s3")
	}
}

func (c Config) OpenFileStore() (filestore.Store, error) {
	if err := c.validateFileStore(); err != nil {
		return nil, err
	}
	f := c.FileStore
	if f != nil && f.Kind == "s3" {
		id, err := LoadProviderToken(f.AccessKeyIDFile)
		if err != nil {
			return nil, errors.New("cannot read file_store.access_key_id_file")
		}
		secret, err := LoadProviderToken(f.SecretAccessKeyFile)
		if err != nil {
			return nil, errors.New("cannot read file_store.secret_access_key_file")
		}
		cfg := f.s3()
		cfg.AccessKeyID = id.Value()
		cfg.SecretAccessKey = secret.Value()
		return filestore.NewS3(cfg)
	}
	dir := c.WebUI.SetupDirectory
	if f != nil {
		dir = f.Path
	} else if dir == "" {
		return nil, nil
	}
	if c.Persistence.Backend == PersistenceBackendMemory {
		dir = filepath.Join(dir, "files-temporary")
		if os.RemoveAll(dir) != nil {
			return nil, errors.New("could not clear file_store temporary folder")
		}
	} else if f == nil {
		dir = filepath.Join(dir, "files")
	}
	return filestore.NewFolder(dir), nil
}
