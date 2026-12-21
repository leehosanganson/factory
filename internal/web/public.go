package restweb

import (
	"errors"
	"fmt"
	"os"
)

// publicEnv puts Factory on the internet: Compose then runs Caddy with a
// trusted certificate for FACTORY_UI_HOSTNAME on ports 80 and 443.
const publicEnv = "FACTORY_PUBLIC"

// ValidatePublicMode refuses to start a public Factory without a valid domain
// name and an admin account created from the environment, so a stranger can
// never reach a first-run setup page. Local mode needs nothing.
func ValidatePublicMode() error {
	switch os.Getenv(publicEnv) {
	case "", "0":
		return nil
	case "1":
	default:
		return fmt.Errorf("%s must be 1 to put Factory on the internet, or empty", publicEnv)
	}
	if err := ValidateUIHostname(os.Getenv(uiHostnameEnv)); err != nil {
		return fmt.Errorf("Factory will not start publicly: %w", err)
	}
	if sharedUIName() == "" {
		return errors.New("Factory will not start publicly without a domain name. Set FACTORY_UI_HOSTNAME to your domain, such as factory.example.com.")
	}
	if os.Getenv("FACTORY_ADMIN_PASSWORD") != "" {
		return errors.New("Factory will not start publicly with FACTORY_ADMIN_PASSWORD: a password file is required when the server is public. Set FACTORY_ADMIN_PASSWORD_FILE instead.")
	}
	if os.Getenv("FACTORY_ADMIN_USERNAME") == "" || os.Getenv("FACTORY_ADMIN_PASSWORD_FILE") == "" {
		return errors.New("Factory will not start publicly without an admin account. Set FACTORY_ADMIN_USERNAME and FACTORY_ADMIN_PASSWORD_FILE.")
	}
	return nil
}
