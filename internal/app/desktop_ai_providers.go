package app

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"

	"finallyshell/internal/ai"
	"finallyshell/internal/config"
	"finallyshell/locales"
)

// The assistant's providers (config.AIProvider): the APIs it can use, each
// named, synced. Which one this device uses by default is its own
// (Settings.AICurrent), the command-line tool one of the choices; a
// conversation switches to another provider, or to the tool, and to
// another of its models, for itself.

// aiRoute is what a request goes through: a provider of the settings, or
// this device's command-line tool (cli set), with the model it uses.
type aiRoute struct {
	provider config.AIProvider
	cli      *config.AICLISettings
	// model is the model the conversation uses, "" for the tool's own.
	model string
}

// ok reports whether the route goes anywhere.
func (r aiRoute) ok() bool { return r.cli != nil || r.provider.ID != "" }

// id is the route's choice: aiCurrentCLI or the provider's ID.
func (r aiRoute) id() string {
	if r.cli != nil {
		return config.AICurrentCLI
	}
	return r.provider.ID
}

// client is a client of the route's provider, without its key.
func (r aiRoute) client() ai.Client {
	return ai.Client{Endpoint: r.provider.Endpoint, Model: r.model, Protocol: r.provider.Protocol}
}

// newAIProviderID is a new provider's ID.
func newAIProviderID() string {
	var b [8]byte
	rand.Read(b[:])
	return "p" + hex.EncodeToString(b[:])
}

// aiProviderName is how a provider shows: its name, else its preset's,
// else its address.
func aiProviderName(p config.AIProvider) string {
	if name := strings.TrimSpace(p.Name); name != "" {
		return name
	}
	for _, preset := range ai.Presets() {
		if preset.ID == p.Preset && preset.Label != "" {
			return preset.Label
		}
	}
	if base, err := ai.BaseURL(p.Endpoint); err == nil {
		return base.Host
	}
	return locales.AiCustom()
}

// aiProtocolName is a protocol as it shows.
func aiProtocolName(protocol string) string {
	switch protocol {
	case ai.ProtocolResponses:
		return locales.AiProtocolResponses()
	case ai.ProtocolAnthropic:
		return locales.AiProtocolAnthropic()
	}
	return locales.AiProtocolOpenAI()
}

// aiDefaultRoute is what this device's assistant uses by default: the
// provider or tool it chose, else the tool when it has one, else the
// first provider.
func (a *App) aiDefaultRoute() aiRoute {
	settings := a.aiSettings()
	cli := a.aiCLISettings()
	switch current := a.settings.AICurrent; {
	case current == config.AICurrentCLI && cli != nil:
		return aiRoute{cli: cli, model: cli.Model}
	case current != "" && current != config.AICurrentCLI:
		if p := settings.ProviderByID(current); p != nil {
			return aiRoute{provider: *p, model: p.Model}
		}
	}
	if cli != nil {
		return aiRoute{cli: cli, model: cli.Model}
	}
	if len(settings.Providers) > 0 {
		p := settings.Providers[0]
		return aiRoute{provider: p, model: p.Model}
	}
	return aiRoute{}
}

// aiRouteOf is what the conversation in state uses: the provider or the
// tool it chose while there is still one, else this device's default; its
// model, while that provider lists it, else the provider's default.
func (a *App) aiRouteOf(state *desktopAIState) aiRoute {
	route := a.aiDefaultRoute()
	if state == nil {
		return route
	}
	switch {
	case state.provider == config.AICurrentCLI:
		if cli := a.aiCLISettings(); cli != nil {
			route = aiRoute{cli: cli, model: cli.Model}
		}
	case state.provider != "":
		if p := a.aiSettings().ProviderByID(state.provider); p != nil {
			route = aiRoute{provider: *p, model: p.Model}
		}
	}
	// The model is the route's: choosing a provider empties it.
	switch {
	case route.cli != nil && state.model != "":
		route.model = state.model
	case route.cli == nil && route.provider.HasModel(state.model):
		route.model = state.model
	}
	return route
}

// aiProviderSecret is the credential store's key of a provider's API key.
func aiProviderSecret(id string) string { return "ai/provider/" + id }

// aiProviderSecrets are the keys a provider's API key may be under: its
// own, and for the one API of before the endpoint's, which it had then.
func aiProviderSecrets(p config.AIProvider) []string {
	keys := []string{aiProviderSecret(p.ID)}
	if p.ID == config.AILegacyProviderID && p.Endpoint != "" {
		keys = append(keys, desktopAISecret(p.Endpoint))
	}
	return keys
}

// aiValidateProvider checks a provider, and that it has a default model
// when model is set.
func aiValidateProvider(p config.AIProvider, model bool) error {
	if _, err := ai.BaseURL(p.Endpoint); err != nil {
		return errors.New(locales.AiEndpointInvalid())
	}
	if model && strings.TrimSpace(p.Model) == "" {
		return errors.New(locales.AiModelMissing())
	}
	if len(p.Model) > 256 {
		return errors.New(locales.AiModelRequired())
	}
	if len(p.Models) >= aiModelsMax || len(strings.Join(p.Models, "")) > aiModelsMax*256 {
		return errors.New(locales.AiTooManyModels())
	}
	for _, m := range p.Models {
		if len(m) > 256 {
			return errors.New(locales.AiTooManyModels())
		}
	}
	return nil
}
