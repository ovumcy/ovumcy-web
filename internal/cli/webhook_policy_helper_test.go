package cli

import "github.com/ovumcy/ovumcy-web/internal/services"

// permissiveWebhookPolicy is for tests whose subject is not the URL policy.
func permissiveWebhookPolicy() services.WebhookURLPolicy {
	return services.WebhookURLPolicy{AllowHTTP: true, AnyPort: true}
}
