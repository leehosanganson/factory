package runtime

import (
	"os"

	restserver "github.com/leehosanganson/factory/internal/server"
	restweb "github.com/leehosanganson/factory/internal/web"
)

// signInTestOriginVariable points the sign-in providers at a fake provider on
// this computer, for browser tests. It accepts only a loopback http origin.
const signInTestOriginVariable = "FACTORY_SIGN_IN_TEST_ORIGIN"

// loadSignInProviders reads the configured providers' client secrets. note,
// when not empty, is a line for the log.
func loadSignInProviders(config *restserver.SignInProvidersConfig, setupDirectory string) (providers []*restweb.SignInProvider, note string, err error) {
	if config == nil {
		return nil, "", nil
	}
	for _, provider := range []struct {
		config *restserver.SignInProviderConfig
		make   func(clientID, clientSecret string) *restweb.SignInProvider
	}{{config.Google, restweb.GoogleSignIn}, {config.GitHub, restweb.GitHubSignIn}} {
		if provider.config == nil {
			continue
		}
		secret, err := restserver.LoadSignInClientSecret(provider.config.ClientSecretFile)
		if err != nil {
			return nil, "", err
		}
		providers = append(providers, provider.make(provider.config.ClientID, secret.Value()))
	}
	if origin := os.Getenv(signInTestOriginVariable); origin != "" {
		if err := restweb.UseSignInTestOrigin(origin, providers...); err != nil {
			return nil, "", err
		}
		note = "sign-in providers use the test endpoints at " + origin + " (" + signInTestOriginVariable + ")"
	}
	if config.OIDC != nil {
		providers = append(providers, restweb.TeamSignIn(*config.OIDC, setupDirectory))
	}
	return providers, note, nil
}
