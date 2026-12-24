package models

import "gorm.io/gorm"

type EncryptedStorageLocation struct {
	Name     string
	Format   EncryptedStorageFormat
	ReadPage func(*gorm.DB, string, int) ([]EncryptedStorageRow, error)
	Replace  func(*gorm.DB, EncryptedStorageRow, []byte) (bool, error)
}

type EncryptedStorageFormat uint8

const (
	EncryptedStorageBytes EncryptedStorageFormat = iota
	EncryptedStorageIntegrationJSON
)

type EncryptedStorageRow struct {
	Cursor         string
	Value          []byte
	AssociatedData string
	AppName        string
}

// ApplicationEncryptedStorage is the reviewed inventory of ciphertext stores.
func ApplicationEncryptedStorage() []EncryptedStorageLocation {
	return []EncryptedStorageLocation{
		{
			Name:     "secrets.data",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadSecretDataPage,
			Replace:  ReplaceSecretData,
		},
		{
			Name:     "app_installation_secrets.value",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadAppInstallationSecretValuePage,
			Replace:  ReplaceAppInstallationSecretValue,
		},
		{
			Name:     "app_installations.configuration",
			Format:   EncryptedStorageIntegrationJSON,
			ReadPage: ReadAppInstallationConfigurationPage,
			Replace:  ReplaceAppInstallationConfiguration,
		},
		{
			Name:     "webhooks.secret",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadWebhookSecretPage,
			Replace:  ReplaceWebhookSecret,
		},
		{
			Name:     "runner_tasks.payload_ciphertext",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadRunnerTaskPayloadPage,
			Replace:  ReplaceRunnerTaskPayload,
		},
		{
			Name:     "runner_task_log_lifecycles.redaction_ciphertext",
			Format:   EncryptedStorageBytes,
			ReadPage: readRunnerLogRedactionPage,
			Replace:  replaceRunnerLogRedaction,
		},
		{
			Name:     "factory_codex_connections.bundle_ciphertext",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadFactoryCodexConnectionBundlePage,
			Replace:  ReplaceFactoryCodexConnectionBundle,
		},
		{
			Name:     "factory_claude_connections.token_ciphertext",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadFactoryClaudeConnectionTokenPage,
			Replace:  ReplaceFactoryClaudeConnectionToken,
		},
		{
			Name:     "factory_claude_connections.code_ciphertext",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadFactoryClaudeConnectionCodePage,
			Replace:  ReplaceFactoryClaudeConnectionCode,
		},
		{
			Name:     "cursor_connections.credential_ciphertext",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadCursorConnectionCredentialPage,
			Replace:  ReplaceCursorConnectionCredential,
		},
		{
			Name:     "factory_codex_leases.secret_ciphertext",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadFactoryCodexLeaseSecretPage,
			Replace:  ReplaceFactoryCodexLeaseSecret,
		},
		{
			Name:     "factory_agent_resource_secrets.value",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadFactoryAgentResourceSecretValuePage,
			Replace:  ReplaceFactoryAgentResourceSecretValue,
		},
		{
			Name:     "hosted_llm_providers.api_key",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadHostedLLMProviderAPIKeyPage,
			Replace:  ReplaceHostedLLMProviderAPIKey,
		},
		{
			Name:     "hosted_llm_providers.management_key",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadHostedLLMProviderManagementKeyPage,
			Replace:  ReplaceHostedLLMProviderManagementKey,
		},
		{
			Name:     "installation_github_apps.encrypted_private_key",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadInstallationGitHubAppPrivateKeyPage,
			Replace:  ReplaceInstallationGitHubAppPrivateKey,
		},
		{
			Name:     "installation_github_apps.encrypted_webhook_secret",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadInstallationGitHubAppWebhookSecretPage,
			Replace:  ReplaceInstallationGitHubAppWebhookSecret,
		},
		{
			Name:     "installation_licenses.encrypted_license",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadInstallationLicensePage,
			Replace:  ReplaceInstallationLicense,
		},
		{
			Name:     "email_settings.smtp_password",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadEmailSettingsSMTPPasswordPage,
			Replace:  ReplaceEmailSettingsSMTPPassword,
		},
		{
			Name:     "bitbucket_forge_installations.system_token",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadBitbucketForgeInstallationSystemTokenPage,
			Replace:  ReplaceBitbucketForgeInstallationSystemToken,
		},
		{
			Name:     "sentry_app_install_grants.access_token",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadSentryAppInstallGrantAccessTokenPage,
			Replace:  ReplaceSentryAppInstallGrantAccessToken,
		},
		{
			Name:     "sentry_app_install_grants.refresh_token",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadSentryAppInstallGrantRefreshTokenPage,
			Replace:  ReplaceSentryAppInstallGrantRefreshToken,
		},
		{
			Name:     "sso_connections.client_secret",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadSSOConnectionClientSecretPage,
			Replace:  ReplaceSSOConnectionClientSecret,
		},
		{
			Name:     "sso_identities.id_token",
			Format:   EncryptedStorageBytes,
			ReadPage: ReadSSOIdentityIDTokenPage,
			Replace:  ReplaceSSOIdentityIDToken,
		},
	}
}

func ReadSecretDataPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("secrets").
		Select("id::text, data, name, ''").
		Where("data IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReplaceSecretData(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE secrets SET data = ? WHERE id = CAST(? AS uuid) AND data = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadAppInstallationSecretValuePage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("app_installation_secrets").
		Select("id::text, value, installation_id::text, ''").
		Where("value IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReplaceAppInstallationSecretValue(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE app_installation_secrets SET value = ? WHERE id = CAST(? AS uuid) AND value = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadAppInstallationConfigurationPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("app_installations").
		Select("id::text, configuration, id::text, app_name").
		Where("configuration IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReplaceAppInstallationConfiguration(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE app_installations SET configuration = CAST(? AS jsonb) WHERE id = CAST(? AS uuid) AND configuration = CAST(? AS jsonb)", string(replacement), row.Cursor, string(row.Value))
	return result.RowsAffected == 1, result.Error
}

func ReadWebhookSecretPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("webhooks").
		Select("id::text, secret, id::text, ''").
		Where("secret IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReplaceWebhookSecret(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE webhooks SET secret = ? WHERE id = CAST(? AS uuid) AND secret = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadRunnerTaskPayloadPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("runner_tasks").
		Select("id::text, payload_ciphertext, id::text, ''").
		Where("payload_ciphertext IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReplaceRunnerTaskPayload(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE runner_tasks SET payload_ciphertext = ? WHERE id = CAST(? AS uuid) AND payload_ciphertext = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func readRunnerLogRedactionPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("runner_task_log_lifecycles").
		Select("task_id::text, redaction_ciphertext, 'runner-log-redaction:' || task_id::text, ''").
		Where("redaction_ciphertext IS NOT NULL")
	if cursor != "" {
		query = query.Where("task_id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("task_id").Limit(limit), limit)
}

func replaceRunnerLogRedaction(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE runner_task_log_lifecycles SET redaction_ciphertext = ? WHERE task_id = CAST(? AS uuid) AND redaction_ciphertext = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadFactoryAgentResourceSecretValuePage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("factory_agent_resource_secrets").
		Select("id::text, value, resource_id::text, ''").
		Where("value IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReadFactoryCodexConnectionBundlePage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("factory_codex_connections").
		Select("id::text, bundle_ciphertext, id::text, ''").
		Where("bundle_ciphertext IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReplaceFactoryCodexConnectionBundle(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE factory_codex_connections SET bundle_ciphertext = ? WHERE id = CAST(? AS uuid) AND bundle_ciphertext = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadFactoryClaudeConnectionTokenPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	return readFactoryClaudeConnectionPage(tx, "token_ciphertext", cursor, limit)
}

func ReplaceFactoryClaudeConnectionToken(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE factory_claude_connections SET token_ciphertext = ? WHERE id = CAST(? AS uuid) AND token_ciphertext = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadFactoryClaudeConnectionCodePage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	return readFactoryClaudeConnectionPage(tx, "code_ciphertext", cursor, limit)
}

func ReplaceFactoryClaudeConnectionCode(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE factory_claude_connections SET code_ciphertext = ? WHERE id = CAST(? AS uuid) AND code_ciphertext = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func readFactoryClaudeConnectionPage(tx *gorm.DB, column, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("factory_claude_connections").
		Select("id::text, " + column + ", id::text, ''").
		Where(column + " IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReadFactoryCodexLeaseSecretPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("factory_codex_leases").
		Select("id::text, secret_ciphertext, connection_id::text, ''").
		Where("secret_ciphertext IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReadCursorConnectionCredentialPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("cursor_connections").Select("id::text, credential_ciphertext, id::text, ''").Where("credential_ciphertext IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReplaceCursorConnectionCredential(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE cursor_connections SET credential_ciphertext = ? WHERE id = CAST(? AS uuid) AND credential_ciphertext = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReplaceFactoryCodexLeaseSecret(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE factory_codex_leases SET secret_ciphertext = ? WHERE id = CAST(? AS uuid) AND secret_ciphertext = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReplaceFactoryAgentResourceSecretValue(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE factory_agent_resource_secrets SET value = ? WHERE id = CAST(? AS uuid) AND value = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadHostedLLMProviderAPIKeyPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("hosted_llm_providers").
		Select("id::text, api_key, 'hosted_llm_key:' || provider, ''").
		Where("api_key IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReplaceHostedLLMProviderAPIKey(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE hosted_llm_providers SET api_key = ? WHERE id = CAST(? AS uuid) AND api_key = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadHostedLLMProviderManagementKeyPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("hosted_llm_providers").
		Select("id::text, management_key, 'hosted_llm_mgmt_key:' || provider, ''").
		Where("management_key IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReplaceHostedLLMProviderManagementKey(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE hosted_llm_providers SET management_key = ? WHERE id = CAST(? AS uuid) AND management_key = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadInstallationGitHubAppPrivateKeyPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("installation_github_apps").
		Select("id::text, encrypted_private_key, 'installation_github_app_private_key', ''").
		Where("encrypted_private_key IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS integer)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReplaceInstallationGitHubAppPrivateKey(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE installation_github_apps SET encrypted_private_key = ? WHERE id = CAST(? AS integer) AND encrypted_private_key = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadInstallationGitHubAppWebhookSecretPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("installation_github_apps").
		Select("id::text, encrypted_webhook_secret, 'installation_github_app_webhook_secret', ''").
		Where("encrypted_webhook_secret IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS integer)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReplaceInstallationGitHubAppWebhookSecret(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE installation_github_apps SET encrypted_webhook_secret = ? WHERE id = CAST(? AS integer) AND encrypted_webhook_secret = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadInstallationLicensePage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("installation_licenses").
		Select("id::text, encrypted_license, 'superplane:installation-license:v1', ''").
		Where("encrypted_license IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS integer)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReplaceInstallationLicense(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE installation_licenses SET encrypted_license = ? WHERE id = CAST(? AS integer) AND encrypted_license = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadEmailSettingsSMTPPasswordPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("email_settings").
		Select("id::text, smtp_password, 'smtp_password', ''").
		Where("smtp_password IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReplaceEmailSettingsSMTPPassword(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE email_settings SET smtp_password = ? WHERE id = CAST(? AS uuid) AND smtp_password = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadBitbucketForgeInstallationSystemTokenPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("bitbucket_forge_installations").
		Select("installation_id::text, system_token, installation_id, ''").
		Where("system_token IS NOT NULL")
	if cursor != "" {
		query = query.Where("installation_id > ?", cursor)
	}
	return scanEncryptedStorageRows(query.Order("installation_id").Limit(limit), limit)
}

func ReplaceBitbucketForgeInstallationSystemToken(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE bitbucket_forge_installations SET system_token = ? WHERE installation_id = ? AND system_token = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadSentryAppInstallGrantAccessTokenPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("sentry_app_install_grants").
		Select("installation_uuid::text, access_token, installation_uuid, ''").
		Where("access_token IS NOT NULL")
	if cursor != "" {
		query = query.Where("installation_uuid > ?", cursor)
	}
	return scanEncryptedStorageRows(query.Order("installation_uuid").Limit(limit), limit)
}

func ReplaceSentryAppInstallGrantAccessToken(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE sentry_app_install_grants SET access_token = ? WHERE installation_uuid = ? AND access_token = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadSentryAppInstallGrantRefreshTokenPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("sentry_app_install_grants").
		Select("installation_uuid::text, refresh_token, installation_uuid, ''").
		Where("refresh_token IS NOT NULL")
	if cursor != "" {
		query = query.Where("installation_uuid > ?", cursor)
	}
	return scanEncryptedStorageRows(query.Order("installation_uuid").Limit(limit), limit)
}

func ReplaceSentryAppInstallGrantRefreshToken(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE sentry_app_install_grants SET refresh_token = ? WHERE installation_uuid = ? AND refresh_token = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadSSOConnectionClientSecretPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("sso_connections").
		Select("id::text, client_secret, '" + SSOClientSecretAssociatedData + "', ''").
		Where("client_secret IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReplaceSSOConnectionClientSecret(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE sso_connections SET client_secret = ? WHERE id = CAST(? AS uuid) AND client_secret = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func ReadSSOIdentityIDTokenPage(tx *gorm.DB, cursor string, limit int) ([]EncryptedStorageRow, error) {
	query := tx.Table("sso_identities").
		Select("id::text, id_token, '" + SSOIDTokenAssociatedData + "', ''").
		Where("id_token IS NOT NULL")
	if cursor != "" {
		query = query.Where("id > CAST(? AS uuid)", cursor)
	}
	return scanEncryptedStorageRows(query.Order("id").Limit(limit), limit)
}

func ReplaceSSOIdentityIDToken(tx *gorm.DB, row EncryptedStorageRow, replacement []byte) (bool, error) {
	result := tx.Exec("UPDATE sso_identities SET id_token = ? WHERE id = CAST(? AS uuid) AND id_token = ?", replacement, row.Cursor, row.Value)
	return result.RowsAffected == 1, result.Error
}

func scanEncryptedStorageRows(query *gorm.DB, limit int) ([]EncryptedStorageRow, error) {
	rows, err := query.Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	page := make([]EncryptedStorageRow, 0, limit)
	for rows.Next() {
		var row EncryptedStorageRow
		if err := rows.Scan(&row.Cursor, &row.Value, &row.AssociatedData, &row.AppName); err != nil {
			return nil, err
		}
		page = append(page, row)
	}
	return page, rows.Err()
}
