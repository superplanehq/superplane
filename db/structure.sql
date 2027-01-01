--
-- PostgreSQL database dump
--

\restrict abcdef123

-- Dumped from database version 17.5 (Debian 17.5-1.pgdg130+1)
-- Dumped by pg_dump version 17.11 (Ubuntu 17.11-1.pgdg22.04+2)

SET statement_timeout = 0;
SET lock_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET transaction_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET xmloption = content;
SET client_min_messages = warning;
SET row_security = off;

--
-- Name: uuid-ossp; Type: EXTENSION; Schema: -; Owner: -
--

CREATE EXTENSION IF NOT EXISTS "uuid-ossp" WITH SCHEMA public;


--
-- Name: EXTENSION "uuid-ossp"; Type: COMMENT; Schema: -; Owner: -
--

COMMENT ON EXTENSION "uuid-ossp" IS 'generate universally unique identifiers (UUIDs)';


--
-- Name: forward_legacy_planning_message_to_task_chat(); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.forward_legacy_planning_message_to_task_chat() RETURNS trigger
    LANGUAGE plpgsql
    AS $$
DECLARE
    planning_session public.factory_planning_sessions%ROWTYPE;
    target_chat_id uuid;
BEGIN
    IF NEW.role NOT IN ('user', 'agent', 'plan') THEN
        RETURN NEW;
    END IF;

    SELECT * INTO planning_session FROM public.factory_planning_sessions
    WHERE id = NEW.session_id AND kind = 'work_order_analysis' AND draft_work_order_id IS NOT NULL;
    IF NOT FOUND THEN
        RETURN NEW;
    END IF;

    INSERT INTO public.task_chats (organization_id, factory_id, work_order_id, state, created_at, updated_at)
    VALUES (planning_session.organization_id, planning_session.factory_id, planning_session.draft_work_order_id,
        'idle', planning_session.created_at, planning_session.updated_at)
    ON CONFLICT (work_order_id) DO NOTHING;

    -- The regular chat writer also locks the chat before allocating a sequence.
    SELECT id INTO target_chat_id FROM public.task_chats
    WHERE work_order_id = planning_session.draft_work_order_id FOR UPDATE;

    INSERT INTO public.task_chat_messages (chat_id, sequence, kind, author_user_id, text, data, delivered, source_message_id, created_at)
    SELECT target_chat_id, COALESCE(MAX(sequence), 0) + 1, CASE NEW.role WHEN 'user' THEN 'user' ELSE 'assistant' END,
        NEW.user_id, NEW.text, jsonb_build_object('source', 'planning_session', 'role', NEW.role), true, NEW.id, NEW.created_at
    FROM public.task_chat_messages WHERE chat_id = target_chat_id
    ON CONFLICT (chat_id, source_message_id) WHERE source_message_id IS NOT NULL AND data->>'source' = 'planning_session' DO NOTHING;

    RETURN NEW;
END;
$$;


SET default_tablespace = '';

SET default_table_access_method = heap;

--
-- Name: account_abuse_events; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.account_abuse_events (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    account_id uuid NOT NULL,
    action text NOT NULL,
    evidence text NOT NULL,
    created_at timestamp with time zone NOT NULL,
    confirmed_by uuid,
    confirmed_at timestamp with time zone,
    notify_after timestamp with time zone
);


--
-- Name: account_abuse_states; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.account_abuse_states (
    account_id uuid NOT NULL,
    activity jsonb NOT NULL
);


--
-- Name: account_linked_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.account_linked_accounts (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    account_id uuid NOT NULL,
    provider character varying(50) NOT NULL,
    provider_id character varying(255) NOT NULL,
    username character varying(255) NOT NULL,
    name character varying(255),
    avatar_url text,
    linked_at timestamp with time zone DEFAULT now() NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    active boolean DEFAULT false NOT NULL,
    CONSTRAINT account_linked_accounts_provider_id_present CHECK ((btrim((provider_id)::text) <> ''::text)),
    CONSTRAINT account_linked_accounts_provider_present CHECK ((btrim((provider)::text) <> ''::text)),
    CONSTRAINT account_linked_accounts_username_present CHECK ((btrim((username)::text) <> ''::text))
);


--
-- Name: account_magic_codes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.account_magic_codes (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    email character varying(255) NOT NULL,
    code_hash character varying(64) NOT NULL,
    expires_at timestamp without time zone NOT NULL,
    used_at timestamp without time zone,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    verify_attempts integer DEFAULT 0 NOT NULL
);


--
-- Name: account_password_auth; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.account_password_auth (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    account_id uuid NOT NULL,
    password_hash character varying(255) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);


--
-- Name: account_providers; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.account_providers (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    account_id uuid NOT NULL,
    provider character varying(50) NOT NULL,
    provider_id character varying(255) NOT NULL,
    username character varying(255),
    email character varying(255),
    name character varying(255),
    avatar_url text,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP
);


--
-- Name: accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.accounts (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    email character varying(255) NOT NULL,
    name character varying(255) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    installation_admin boolean DEFAULT false NOT NULL,
    password_changed_at timestamp with time zone,
    blocked_at timestamp with time zone,
    deleted_at timestamp with time zone,
    welcome_credit_granted_at timestamp with time zone,
    suspended_until timestamp with time zone,
    banned_at timestamp with time zone
);


--
-- Name: app_installation_requests; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.app_installation_requests (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    app_installation_id uuid NOT NULL,
    state character varying(32) NOT NULL,
    type character varying(32) NOT NULL,
    run_at timestamp without time zone NOT NULL,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    spec jsonb
);


--
-- Name: app_installation_secrets; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.app_installation_secrets (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    installation_id uuid NOT NULL,
    name character varying(64) NOT NULL,
    value bytea NOT NULL,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    editable boolean DEFAULT false NOT NULL,
    label text,
    description text
);


--
-- Name: app_installation_subscriptions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.app_installation_subscriptions (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    installation_id uuid NOT NULL,
    workflow_id uuid NOT NULL,
    node_id character varying(128) NOT NULL,
    configuration jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL
);


--
-- Name: app_installations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.app_installations (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    app_name character varying(255) NOT NULL,
    installation_name character varying(255) NOT NULL,
    state character varying(32) NOT NULL,
    state_description character varying(1024),
    configuration jsonb DEFAULT '{}'::jsonb NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    browser_action jsonb,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    deleted_at timestamp with time zone,
    capabilities jsonb DEFAULT '[]'::jsonb NOT NULL,
    properties jsonb DEFAULT '[]'::jsonb NOT NULL,
    setup_state jsonb
);


--
-- Name: app_messages; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.app_messages (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    canvas_id uuid NOT NULL,
    node_id character varying(128) NOT NULL,
    payload jsonb NOT NULL,
    created_at timestamp without time zone DEFAULT now() NOT NULL,
    source_run_id uuid
);


--
-- Name: application_encryption_keys; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.application_encryption_keys (
    id uuid NOT NULL,
    wrapped_key bytea NOT NULL,
    master_key_ref text NOT NULL,
    state text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT application_encryption_keys_state_check CHECK ((state = ANY (ARRAY['active'::text, 'available'::text])))
);


--
-- Name: application_encryption_migrations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.application_encryption_migrations (
    id uuid NOT NULL,
    target_key_id uuid NOT NULL,
    state text NOT NULL,
    registry_version integer NOT NULL,
    storage_location text NOT NULL,
    cursor text DEFAULT ''::text NOT NULL,
    error_message text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    completed_at timestamp with time zone,
    CONSTRAINT application_encryption_migrations_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'running'::text, 'auditing'::text, 'failed'::text, 'completed'::text])))
);


--
-- Name: automations_as_code; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.automations_as_code (
    id uuid NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    name text NOT NULL,
    source text NOT NULL,
    revision bigint NOT NULL,
    artifact_id text NOT NULL,
    artifact_revision text NOT NULL,
    CONSTRAINT automations_as_code_revision_check CHECK ((revision > 0))
);


--
-- Name: billing_plans; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.billing_plans (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    key text NOT NULL,
    name text NOT NULL,
    category text NOT NULL,
    visibility text DEFAULT 'private'::text NOT NULL,
    price_cents bigint DEFAULT 0 NOT NULL,
    per_seat boolean DEFAULT false NOT NULL,
    polar_product_id text,
    seat_limit integer,
    parallel_task_limit integer,
    credit_amount_cents bigint DEFAULT 0 NOT NULL,
    credit_frequency text DEFAULT 'none'::text NOT NULL,
    credit_expiration text DEFAULT 'never'::text NOT NULL,
    credit_validity_days integer,
    trial_credit_cents bigint DEFAULT 0 NOT NULL,
    trial_length_days integer DEFAULT 14 NOT NULL,
    markup_bps integer,
    features jsonb DEFAULT '[]'::jsonb NOT NULL,
    require_payment_method boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT billing_plans_category_check CHECK ((category = ANY (ARRAY['none'::text, 'trial'::text, 'paid'::text]))),
    CONSTRAINT billing_plans_check CHECK (((credit_expiration <> 'after_days'::text) OR (credit_validity_days > 0))),
    CONSTRAINT billing_plans_credit_amount_cents_check CHECK ((credit_amount_cents >= 0)),
    CONSTRAINT billing_plans_credit_expiration_check CHECK ((credit_expiration = ANY (ARRAY['period_end'::text, 'after_days'::text, 'never'::text]))),
    CONSTRAINT billing_plans_credit_frequency_check CHECK ((credit_frequency = ANY (ARRAY['none'::text, 'once'::text, 'billing_period'::text]))),
    CONSTRAINT billing_plans_key_check CHECK ((key ~ '^[a-z][a-z0-9_]*$'::text)),
    CONSTRAINT billing_plans_markup_bps_check CHECK ((markup_bps >= 0)),
    CONSTRAINT billing_plans_name_check CHECK ((btrim(name) <> ''::text)),
    CONSTRAINT billing_plans_parallel_task_limit_check CHECK ((parallel_task_limit > 0)),
    CONSTRAINT billing_plans_price_cents_check CHECK ((price_cents >= 0)),
    CONSTRAINT billing_plans_seat_limit_check CHECK ((seat_limit > 0)),
    CONSTRAINT billing_plans_trial_credit_cents_check CHECK ((trial_credit_cents >= 0)),
    CONSTRAINT billing_plans_trial_length_days_check CHECK ((trial_length_days > 0)),
    CONSTRAINT billing_plans_visibility_check CHECK ((visibility = ANY (ARRAY['public'::text, 'private'::text])))
);


--
-- Name: bitbucket_forge_installations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.bitbucket_forge_installations (
    installation_id text NOT NULL,
    workspace_uuid text DEFAULT ''::text NOT NULL,
    workspace_slug text DEFAULT ''::text NOT NULL,
    installer_account_id text DEFAULT ''::text NOT NULL,
    api_base_url text DEFAULT ''::text NOT NULL,
    system_token bytea,
    token_expires_at timestamp without time zone,
    last_delivery_at timestamp without time zone,
    installed_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    uninstalled_at timestamp without time zone,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);


--
-- Name: built_in_automation_resets; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.built_in_automation_resets (
    template_id character varying(255) NOT NULL,
    account_id uuid,
    reset_at timestamp without time zone NOT NULL
);


--
-- Name: canvas_memories; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.canvas_memories (
    canvas_id uuid NOT NULL,
    namespace text NOT NULL,
    "values" jsonb NOT NULL,
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    source text DEFAULT 'node'::text NOT NULL
);


--
-- Name: canvas_subscriptions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.canvas_subscriptions (
    source_canvas_id uuid NOT NULL,
    target_canvas_id uuid NOT NULL,
    target_node_id character varying(128) NOT NULL
);


--
-- Name: casbin_rule; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.casbin_rule (
    id integer NOT NULL,
    ptype character varying(100),
    v0 character varying(100),
    v1 character varying(100),
    v2 character varying(100),
    v3 character varying(100),
    v4 character varying(100),
    v5 character varying(100)
);


--
-- Name: casbin_rule_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.casbin_rule_id_seq
    AS integer
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: casbin_rule_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.casbin_rule_id_seq OWNED BY public.casbin_rule.id;


--
-- Name: cli_device_sessions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.cli_device_sessions (
    id uuid NOT NULL,
    device_hash text NOT NULL,
    user_code text NOT NULL,
    failed_code_attempts integer DEFAULT 0 NOT NULL,
    state text NOT NULL,
    started_from text NOT NULL,
    created_at timestamp with time zone NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    account_id uuid,
    password_version text DEFAULT ''::text NOT NULL,
    sso text DEFAULT ''::text NOT NULL,
    token_hash text,
    session_started_at timestamp with time zone,
    session_expires_at timestamp with time zone,
    renewable boolean DEFAULT false NOT NULL,
    refresh_token_hash text,
    refresh_token_expires_at timestamp with time zone,
    CONSTRAINT cli_device_sessions_check CHECK (((state <> ALL (ARRAY['approved'::text, 'redeemed'::text])) OR ((account_id IS NOT NULL) AND (session_started_at IS NOT NULL)))),
    CONSTRAINT cli_device_sessions_failed_code_attempts_check CHECK (((failed_code_attempts >= 0) AND (failed_code_attempts <= 5))),
    CONSTRAINT cli_device_sessions_refresh_pair CHECK (((refresh_token_hash IS NULL) = (refresh_token_expires_at IS NULL))),
    CONSTRAINT cli_device_sessions_state_check CHECK ((state = ANY (ARRAY['pending'::text, 'approved'::text, 'denied'::text, 'cancelled'::text, 'redeemed'::text, 'revoked'::text])))
);


--
-- Name: cli_refresh_tokens; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.cli_refresh_tokens (
    hash text NOT NULL,
    session_id uuid NOT NULL,
    access_hash text NOT NULL,
    retain_until timestamp with time zone NOT NULL,
    retry_until timestamp with time zone,
    next_access_hash text,
    next_refresh_hash text
);


--
-- Name: cli_workspace_onboardings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.cli_workspace_onboardings (
    id uuid NOT NULL,
    session_id uuid NOT NULL,
    account_id uuid NOT NULL,
    organization_id uuid,
    repository text DEFAULT ''::text NOT NULL,
    status text NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    repository_host text DEFAULT ''::text NOT NULL,
    CONSTRAINT cli_workspace_onboardings_check CHECK (((status <> 'ready'::text) OR (organization_id IS NOT NULL))),
    CONSTRAINT cli_workspace_onboardings_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'ready'::text, 'cancelled'::text])))
);


--
-- Name: credit_packs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.credit_packs (
    id uuid NOT NULL,
    name text NOT NULL,
    amount_cents bigint NOT NULL,
    enabled boolean DEFAULT false NOT NULL,
    polar_product_id text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted_at timestamp with time zone,
    CONSTRAINT credit_packs_amount_cents_check CHECK (((amount_cents = 0) OR ((amount_cents >= 50) AND (amount_cents <= 99999999)))),
    CONSTRAINT credit_packs_name_check CHECK ((length(TRIM(BOTH FROM name)) > 0))
);


--
-- Name: cursor_connections; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.cursor_connections (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    organization_id uuid NOT NULL,
    owner_user_id uuid NOT NULL,
    credential_ciphertext bytea,
    credential_expires_at timestamp with time zone,
    attempt_id uuid,
    attempt_expires_at timestamp with time zone,
    login_url text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    catalog_models jsonb,
    catalog_observed_at timestamp with time zone,
    catalog_refresh_id uuid,
    catalog_refresh_until timestamp with time zone,
    catalog_retry_at timestamp with time zone,
    grok_models_used_percent double precision,
    other_models_used_percent double precision,
    model_usage_observed_at timestamp with time zone,
    plan_used_percent double precision,
    plan_period_end timestamp with time zone,
    usage_observed_at timestamp with time zone,
    usage_credential_version bytea,
    CONSTRAINT cursor_connections_attempt CHECK (((attempt_id IS NULL) = (attempt_expires_at IS NULL))),
    CONSTRAINT cursor_connections_credential CHECK (((credential_ciphertext IS NULL) = (credential_expires_at IS NULL))),
    CONSTRAINT cursor_connections_grok_models_used_percent_check CHECK (((grok_models_used_percent >= (0)::double precision) AND (grok_models_used_percent <= (100)::double precision))),
    CONSTRAINT cursor_connections_other_models_used_percent_check CHECK (((other_models_used_percent >= (0)::double precision) AND (other_models_used_percent <= (100)::double precision))),
    CONSTRAINT cursor_connections_plan_used_percent_check CHECK (((plan_used_percent >= (0)::double precision) AND (plan_used_percent <= (100)::double precision)))
);


--
-- Name: cursor_login_attempt_ids; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.cursor_login_attempt_ids (
    organization_id uuid NOT NULL,
    owner_user_id uuid NOT NULL,
    attempt_id uuid NOT NULL,
    expires_at timestamp with time zone NOT NULL
);


--
-- Name: data_migrations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.data_migrations (
    version bigint NOT NULL,
    dirty boolean NOT NULL
);


--
-- Name: datadog_webhook_receipts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.datadog_webhook_receipts (
    id uuid NOT NULL,
    received_at timestamp with time zone DEFAULT now() NOT NULL,
    integration_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    event_type text DEFAULT ''::text NOT NULL,
    alert_transition text DEFAULT ''::text NOT NULL,
    alert_id text DEFAULT ''::text NOT NULL,
    service text DEFAULT ''::text NOT NULL,
    issue_id text DEFAULT ''::text NOT NULL,
    http_status integer NOT NULL,
    outcome text NOT NULL,
    subscription_count integer DEFAULT 0 NOT NULL,
    task_ids text DEFAULT ''::text NOT NULL
);


--
-- Name: email_settings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.email_settings (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    provider character varying(50) NOT NULL,
    smtp_host character varying(255),
    smtp_port integer,
    smtp_username character varying(255),
    smtp_password bytea,
    smtp_from_name character varying(255),
    smtp_from_email character varying(255),
    smtp_use_tls boolean DEFAULT false NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP
);


--
-- Name: factories; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factories (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted_at timestamp with time zone,
    key character varying(5) NOT NULL,
    next_work_order_number bigint DEFAULT 1 NOT NULL,
    onboarding_completed_at timestamp with time zone,
    onboarding_config jsonb DEFAULT '{}'::jsonb NOT NULL,
    hosted_spend_budget_cents bigint,
    planning_enabled boolean DEFAULT true NOT NULL,
    planning_clarity boolean DEFAULT false NOT NULL,
    planning_confidence boolean DEFAULT true NOT NULL,
    planning_setup_completed boolean DEFAULT false NOT NULL,
    planning_auto_start_line_id uuid,
    public boolean DEFAULT false NOT NULL,
    public_badge_enabled boolean DEFAULT false NOT NULL,
    public_badge_show_cost boolean DEFAULT false NOT NULL,
    public_badge_token text,
    url_id text NOT NULL,
    assistant jsonb,
    assistant_canvas_id uuid,
    CONSTRAINT factories_hosted_spend_budget_non_negative CHECK (((hosted_spend_budget_cents IS NULL) OR (hosted_spend_budget_cents >= 0))),
    CONSTRAINT factories_key_format_check CHECK (((key)::text ~ '^[A-Z]{2,5}$'::text)),
    CONSTRAINT factories_url_id_format_check CHECK ((url_id ~ '^[a-z0-9]{8}$'::text))
);


--
-- Name: factory_agent_resource_secrets; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_agent_resource_secrets (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    resource_id uuid NOT NULL,
    name text NOT NULL,
    value bytea NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: factory_agent_resources; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_agent_resources (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    kind text NOT NULL,
    name text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    config jsonb DEFAULT '{}'::jsonb NOT NULL,
    oauth_status text DEFAULT ''::text NOT NULL,
    oauth_error text DEFAULT ''::text NOT NULL,
    oauth_connected_by uuid,
    oauth_connected_at timestamp with time zone,
    oauth_metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    oauth_pending_state text DEFAULT ''::text NOT NULL,
    oauth_pending_expiry timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    oauth_pending_account_id uuid,
    oauth_pending_session_id uuid
);


--
-- Name: factory_assignment_rotations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_assignment_rotations (
    factory_id uuid NOT NULL,
    purpose text NOT NULL,
    member_ids jsonb DEFAULT '[]'::jsonb NOT NULL,
    cursor bigint DEFAULT 0 NOT NULL,
    CONSTRAINT factory_assignment_rotations_cursor_check CHECK ((cursor >= 0)),
    CONSTRAINT factory_assignment_rotations_member_ids_check CHECK ((jsonb_typeof(member_ids) = 'array'::text))
);


--
-- Name: factory_claude_connections; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_claude_connections (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    owner_user_id uuid NOT NULL,
    status character varying(32) NOT NULL,
    resume_status character varying(32) DEFAULT ''::character varying NOT NULL,
    login_generation bigint DEFAULT 0 NOT NULL,
    login_task_id uuid,
    login_started_at timestamp with time zone,
    authorize_url text DEFAULT ''::text NOT NULL,
    login_error text DEFAULT ''::text NOT NULL,
    code_ciphertext bytea,
    code_submitted_at timestamp with time zone,
    token_ciphertext bytea,
    credential_version bigint DEFAULT 0 NOT NULL,
    account_label text DEFAULT ''::text NOT NULL,
    connected_at timestamp with time zone,
    expires_at timestamp with time zone,
    usage_windows jsonb DEFAULT '[]'::jsonb NOT NULL,
    usage_observed_at timestamp with time zone,
    available_models jsonb DEFAULT '[]'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    revocation_pending_at timestamp with time zone,
    catalog_task_id uuid,
    catalog_loaded_at timestamp with time zone,
    login_attempt integer DEFAULT 0 NOT NULL,
    CONSTRAINT factory_claude_connections_status_check CHECK (((status)::text = ANY ((ARRAY['pending'::character varying, 'ready'::character varying, 'reconnect_required'::character varying, 'disconnected'::character varying])::text[]))),
    CONSTRAINT factory_claude_connections_version_check CHECK (((login_generation >= 0) AND (credential_version >= 0)))
);


--
-- Name: factory_claude_run_leases; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_claude_run_leases (
    task_id uuid NOT NULL,
    connection_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    credential_version bigint NOT NULL,
    CONSTRAINT factory_claude_run_leases_credential_version_check CHECK ((credential_version > 0))
);


--
-- Name: factory_codex_connections; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_codex_connections (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    owner_user_id uuid NOT NULL,
    status character varying(32) NOT NULL,
    resume_status character varying(32) DEFAULT ''::character varying NOT NULL,
    verification_url text DEFAULT ''::text NOT NULL,
    verification_code text DEFAULT ''::text NOT NULL,
    account_label text DEFAULT ''::text NOT NULL,
    bundle_ciphertext bytea,
    credential_version bigint DEFAULT 0 NOT NULL,
    final_checkpoint_version bigint DEFAULT 0 NOT NULL,
    reservation_generation bigint DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    usage_limits jsonb DEFAULT '[]'::jsonb NOT NULL,
    usage_observed_at timestamp with time zone,
    available_models jsonb DEFAULT '[]'::jsonb NOT NULL,
    revocation_pending_at timestamp with time zone,
    CONSTRAINT factory_codex_connections_status_check CHECK (((status)::text = ANY ((ARRAY['pending'::character varying, 'finishing'::character varying, 'ready'::character varying, 'reconnect_required'::character varying, 'disconnected'::character varying])::text[]))),
    CONSTRAINT factory_codex_connections_version_check CHECK (((credential_version >= 0) AND (final_checkpoint_version >= 0) AND (final_checkpoint_version <= credential_version) AND (reservation_generation >= 0)))
);


--
-- Name: factory_codex_leases; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_codex_leases (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    connection_id uuid NOT NULL,
    task_id uuid NOT NULL,
    generation bigint NOT NULL,
    purpose character varying(16) NOT NULL,
    secret_hash text DEFAULT ''::text NOT NULL,
    secret_ciphertext bytea,
    started_version bigint DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    revoked_at timestamp with time zone,
    factory_id uuid,
    CONSTRAINT factory_codex_leases_generation_check CHECK (((generation >= 1) AND (started_version >= 0))),
    CONSTRAINT factory_codex_leases_purpose_check CHECK (((purpose)::text = ANY ((ARRAY['login'::character varying, 'run'::character varying])::text[]))),
    CONSTRAINT factory_codex_leases_scope_check CHECK (((((purpose)::text = 'login'::text) AND (factory_id IS NULL)) OR (((purpose)::text = 'run'::text) AND (factory_id IS NOT NULL))))
);


--
-- Name: factory_configuration_automations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_configuration_automations (
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    line_id uuid NOT NULL,
    stage_key text NOT NULL,
    manifest_id text NOT NULL,
    canvas_id uuid NOT NULL,
    binding jsonb DEFAULT '{}'::jsonb NOT NULL,
    supplied_inputs jsonb DEFAULT '{}'::jsonb NOT NULL
);


--
-- Name: factory_configuration_sources; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_configuration_sources (
    factory_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    line_id uuid NOT NULL,
    integration_id uuid NOT NULL,
    installation_id bigint NOT NULL,
    repository_id bigint NOT NULL,
    repository text NOT NULL,
    branch text NOT NULL,
    manifest_path text NOT NULL,
    service_actor_id uuid NOT NULL,
    generation bigint DEFAULT 1 NOT NULL,
    enabled boolean DEFAULT false NOT NULL,
    status text DEFAULT 'disabled'::text NOT NULL,
    latest_attempt_id uuid,
    run_at timestamp with time zone,
    trigger text DEFAULT 'configure'::text NOT NULL,
    initiating_user_id uuid,
    claim_expires_at timestamp with time zone,
    retry_count integer DEFAULT 0 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    configured_by_user_id uuid,
    last_successful_attempt_id uuid,
    diagnostic_attempt_id uuid,
    provider text DEFAULT 'github'::text NOT NULL,
    installation_external_id text DEFAULT ''::text NOT NULL,
    repository_external_id text DEFAULT ''::text NOT NULL,
    CONSTRAINT factory_configuration_sources_identity CHECK ((((provider = 'github'::text) AND (installation_id > 0) AND (repository_id > 0) AND (installation_external_id = ''::text) AND (repository_external_id = ''::text)) OR ((provider = 'bitbucket'::text) AND (installation_id = 0) AND (repository_id = 0) AND (installation_external_id <> ''::text) AND (repository_external_id <> ''::text)))),
    CONSTRAINT factory_configuration_sources_provider CHECK ((provider = ANY (ARRAY['github'::text, 'bitbucket'::text]))),
    CONSTRAINT factory_configuration_sources_status CHECK ((status = ANY (ARRAY['disabled'::text, 'pending'::text, 'syncing'::text, 'successful'::text, 'failed'::text]))),
    CONSTRAINT factory_configuration_sources_trigger CHECK ((trigger = ANY (ARRAY['configure'::text, 'push'::text, 'manual'::text, 'retry'::text, 'webhook_ready'::text])))
);


--
-- Name: factory_configuration_sync_attempts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_configuration_sync_attempts (
    id uuid NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    generation bigint NOT NULL,
    source_snapshot jsonb NOT NULL,
    trigger text NOT NULL,
    initiating_user_id uuid,
    commit text DEFAULT ''::text NOT NULL,
    outcome text NOT NULL,
    diagnostics jsonb DEFAULT '[]'::jsonb NOT NULL,
    changes jsonb DEFAULT '[]'::jsonb NOT NULL,
    started_at timestamp with time zone NOT NULL,
    finished_at timestamp with time zone,
    CONSTRAINT factory_configuration_sync_attempts_outcome CHECK ((outcome = ANY (ARRAY['syncing'::text, 'successful'::text, 'failed'::text])))
);


--
-- Name: factory_configuration_webhook_deliveries; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_configuration_webhook_deliveries (
    webhook_id uuid NOT NULL,
    delivery text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: factory_cursor_run_leases; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_cursor_run_leases (
    task_id uuid NOT NULL,
    connection_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    execution_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    owner_user_id uuid NOT NULL,
    assigned_at timestamp with time zone NOT NULL,
    credential_version bytea NOT NULL,
    model text NOT NULL,
    runner_version text NOT NULL,
    admitted_runner_id uuid,
    grant_expires_at timestamp with time zone,
    stream_id uuid,
    upstream_id uuid,
    next_sequence bigint DEFAULT 0 NOT NULL,
    CONSTRAINT factory_cursor_run_leases_credential_version_check CHECK ((octet_length(credential_version) = 32))
);


--
-- Name: factory_intakes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_intakes (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    canvas_id uuid NOT NULL,
    source character varying(64) NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    initial_import_status character varying(32) DEFAULT 'unspecified'::character varying NOT NULL,
    initial_import_item_count integer,
    paused_at timestamp with time zone,
    CONSTRAINT factory_intakes_initial_import_count_valid CHECK (((((initial_import_status)::text = 'completed'::text) AND (initial_import_item_count IS NOT NULL) AND (initial_import_item_count >= 0)) OR (((initial_import_status)::text <> 'completed'::text) AND (initial_import_item_count IS NULL)))),
    CONSTRAINT factory_intakes_initial_import_status_valid CHECK (((initial_import_status)::text = ANY ((ARRAY['unspecified'::character varying, 'pending'::character varying, 'completed'::character varying, 'failed'::character varying, 'skipped'::character varying])::text[])))
);


--
-- Name: factory_lines; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_lines (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    name text NOT NULL,
    steps jsonb DEFAULT '[]'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    column_colors jsonb DEFAULT '{}'::jsonb NOT NULL,
    stages jsonb DEFAULT '[]'::jsonb NOT NULL
);


--
-- Name: factory_llm_model_allowlists; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_llm_model_allowlists (
    factory_id uuid NOT NULL,
    provider text NOT NULL,
    funding_source text NOT NULL,
    allowed_models jsonb DEFAULT '[]'::jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    inherit_parent boolean,
    CONSTRAINT factory_llm_model_allowlists_funding CHECK ((funding_source = ANY (ARRAY['hosted'::text, 'byok'::text, 'subscription'::text]))),
    CONSTRAINT factory_llm_model_allowlists_known_provider CHECK ((((funding_source = 'subscription'::text) AND (provider = ANY (ARRAY['anthropic'::text, 'openai'::text, 'cursor'::text]))) OR ((funding_source <> 'subscription'::text) AND (provider = ANY (ARRAY['anthropic'::text, 'openai'::text, 'openrouter'::text, 'custom'::text])))))
);


--
-- Name: factory_planning_session_activities; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_planning_session_activities (
    id uuid NOT NULL,
    session_id uuid NOT NULL,
    schema_version integer NOT NULL,
    provider text NOT NULL,
    status text NOT NULL,
    last_sequence bigint NOT NULL,
    snapshot jsonb NOT NULL,
    started_at timestamp with time zone NOT NULL,
    completed_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: factory_planning_session_messages; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_planning_session_messages (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    session_id uuid NOT NULL,
    role text NOT NULL,
    text text NOT NULL,
    delivered boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    user_id uuid,
    activity_id uuid
);


--
-- Name: factory_planning_session_work_orders; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_planning_session_work_orders (
    session_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: factory_planning_sessions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_planning_sessions (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    created_by_user_id uuid,
    repository text NOT NULL,
    state text NOT NULL,
    canvas_id uuid,
    canvas_run_id uuid,
    draft_title text DEFAULT ''::text NOT NULL,
    draft_description text DEFAULT ''::text NOT NULL,
    draft_work_order_id uuid,
    wait_state text DEFAULT ''::text NOT NULL,
    wait_kind text DEFAULT ''::text NOT NULL,
    wait_text text DEFAULT ''::text NOT NULL,
    wait_work_order_id uuid,
    wait_work_order_key text DEFAULT ''::text NOT NULL,
    survey_id uuid,
    survey jsonb,
    heartbeat_at timestamp with time zone DEFAULT now() NOT NULL,
    ended_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    selectable_model_key text DEFAULT ''::text NOT NULL,
    kind text NOT NULL,
    CONSTRAINT factory_planning_sessions_kind_check CHECK ((kind = ANY (ARRAY['task_creation'::text, 'work_order_analysis'::text]))),
    CONSTRAINT factory_planning_sessions_task_creation_creator_check CHECK (((kind <> 'task_creation'::text) OR (created_by_user_id IS NOT NULL)))
);


--
-- Name: factory_pr_feedback_handlers; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_pr_feedback_handlers (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    canvas_id uuid NOT NULL,
    subject character varying(64) NOT NULL,
    source character varying(64) NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    maximum_attempts integer,
    CONSTRAINT factory_pr_feedback_handlers_maximum_attempts_positive CHECK (((maximum_attempts IS NULL) OR (maximum_attempts > 0)))
);


--
-- Name: factory_pull_request_revisions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_pull_request_revisions (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    pull_request_id uuid NOT NULL,
    sha text NOT NULL,
    observed_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT factory_pull_request_revisions_sha_present CHECK ((btrim(sha) <> ''::text))
);


--
-- Name: factory_pull_request_runs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_pull_request_runs (
    pull_request_id uuid NOT NULL,
    run_id uuid NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    feedback_handler_id uuid,
    revision_id uuid,
    access character varying(32) DEFAULT 'concurrent'::character varying NOT NULL,
    state character varying(32) DEFAULT 'active'::character varying NOT NULL,
    attempt integer,
    attempt_limit integer,
    access_requested_at timestamp with time zone,
    access_granted_at timestamp with time zone,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    title text DEFAULT ''::text NOT NULL,
    fixes_continued_at timestamp with time zone,
    CONSTRAINT factory_pull_request_runs_access_valid CHECK (((access)::text = ANY ((ARRAY['concurrent'::character varying, 'waiting'::character varying, 'exclusive'::character varying, 'released'::character varying])::text[]))),
    CONSTRAINT factory_pull_request_runs_attempt_limit_positive CHECK (((attempt_limit IS NULL) OR (attempt_limit > 0))),
    CONSTRAINT factory_pull_request_runs_attempt_positive CHECK (((attempt IS NULL) OR (attempt > 0))),
    CONSTRAINT factory_pull_request_runs_state_valid CHECK (((state)::text = ANY ((ARRAY['active'::character varying, 'finished'::character varying, 'limit_reached'::character varying])::text[])))
);


--
-- Name: factory_pull_requests; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_pull_requests (
    id uuid NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    provider text NOT NULL,
    external_id text,
    repository text NOT NULL,
    number bigint NOT NULL,
    url text NOT NULL,
    title text DEFAULT ''::text NOT NULL,
    state text NOT NULL,
    merged_at timestamp with time zone,
    closed_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    current_revision_id uuid,
    active_mutation_run_id uuid,
    mergeable boolean DEFAULT false NOT NULL,
    merge_blocked_reason text DEFAULT ''::text NOT NULL,
    merge_blocked_message text DEFAULT ''::text NOT NULL,
    mergeable_head_sha text DEFAULT ''::text NOT NULL,
    mergeable_allowed_methods text DEFAULT ''::text NOT NULL,
    draft_state_updated_at timestamp with time zone,
    CONSTRAINT factory_pull_requests_number_positive CHECK ((number > 0)),
    CONSTRAINT factory_pull_requests_state_valid CHECK ((state = ANY (ARRAY['open'::text, 'draft'::text, 'closed'::text, 'merged'::text])))
);


--
-- Name: factory_run_assignments; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_run_assignments (
    run_id uuid NOT NULL,
    purpose text NOT NULL,
    factory_id uuid NOT NULL,
    owner_user_id uuid NOT NULL,
    first_task_used boolean DEFAULT false NOT NULL
);


--
-- Name: factory_task_labels; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_task_labels (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    factory_id uuid NOT NULL,
    name text NOT NULL,
    normalized_name text NOT NULL,
    CONSTRAINT factory_task_labels_name_check CHECK (((char_length(name) >= 1) AND (char_length(name) <= 64)))
);


--
-- Name: factory_velocity_repository_merges; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_velocity_repository_merges (
    id uuid NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    repository text NOT NULL,
    number bigint NOT NULL,
    source text DEFAULT 'people'::text NOT NULL,
    author_login text NOT NULL,
    author_name text DEFAULT ''::text NOT NULL,
    author_avatar_url text DEFAULT ''::text NOT NULL,
    merged_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    provider text DEFAULT 'github'::text NOT NULL,
    author_uuid text DEFAULT ''::text NOT NULL,
    CONSTRAINT factory_velocity_repository_merges_number_positive CHECK ((number > 0)),
    CONSTRAINT factory_velocity_repository_merges_source_valid CHECK ((source = ANY (ARRAY['people'::text, 'agent'::text])))
);


--
-- Name: factory_velocity_syncs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_velocity_syncs (
    factory_id uuid NOT NULL,
    repository text DEFAULT ''::text NOT NULL,
    synced_at timestamp with time zone,
    backfilled_from timestamp with time zone,
    error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    sync_state integer DEFAULT 0 NOT NULL,
    scope_repository text DEFAULT ''::text NOT NULL
);


--
-- Name: factory_work_order_artifact_versions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_work_order_artifact_versions (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    artifact_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    version bigint NOT NULL,
    run_id uuid,
    data jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: factory_work_order_artifacts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_work_order_artifacts (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    type character varying(32) NOT NULL,
    data jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_by_id uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    key character varying(512),
    plan_publication_verified boolean DEFAULT false NOT NULL
);


--
-- Name: factory_work_order_assignees; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_work_order_assignees (
    work_order_id uuid NOT NULL,
    user_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: factory_work_order_attached_runs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_work_order_attached_runs (
    work_order_id uuid NOT NULL,
    run_id uuid NOT NULL,
    stage_key text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: factory_work_order_checks; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_work_order_checks (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    key character varying(255) NOT NULL,
    name character varying(255) NOT NULL,
    score double precision NOT NULL,
    max_score double precision NOT NULL,
    format character varying(16) DEFAULT 'fraction'::character varying NOT NULL,
    level character varying(16) DEFAULT 'neutral'::character varying NOT NULL,
    previous_score double precision,
    summary text DEFAULT ''::text NOT NULL,
    analysis text DEFAULT ''::text NOT NULL,
    automation jsonb,
    run_id uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    recent_scores jsonb,
    source character varying(16) DEFAULT 'automation'::character varying NOT NULL,
    repository character varying(255) DEFAULT ''::character varying NOT NULL
);


--
-- Name: factory_work_order_comment_mentions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_work_order_comment_mentions (
    comment_id uuid NOT NULL,
    user_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: factory_work_order_comments; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_work_order_comments (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    author_user_id uuid,
    author_kind text NOT NULL,
    automation jsonb,
    source_run_id uuid,
    body text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT factory_work_order_comments_author_kind_check CHECK ((author_kind = ANY (ARRAY['user'::text, 'automation'::text])))
);


--
-- Name: factory_work_order_events; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_work_order_events (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    work_order_id uuid NOT NULL,
    type text NOT NULL,
    data jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: factory_work_order_executions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_work_order_executions (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    line_id uuid NOT NULL,
    step_index integer NOT NULL,
    step_name text NOT NULL,
    run_id uuid,
    status character varying(32) DEFAULT 'pending'::character varying NOT NULL,
    result character varying(32) DEFAULT ''::character varying NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    finished_at timestamp with time zone,
    total_tokens bigint DEFAULT 0 NOT NULL,
    cost_cents bigint DEFAULT 0 NOT NULL,
    line_dispatch_id uuid NOT NULL,
    duration_seconds bigint DEFAULT 0 NOT NULL,
    failure_reason text
);


--
-- Name: factory_work_order_labels; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_work_order_labels (
    factory_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    label_id uuid NOT NULL
);


--
-- Name: factory_work_order_line_dispatches; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_work_order_line_dispatches (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    line_id uuid NOT NULL,
    line_name text NOT NULL,
    steps jsonb DEFAULT '[]'::jsonb NOT NULL,
    state character varying(32) DEFAULT 'active'::character varying NOT NULL,
    result character varying(32) DEFAULT ''::character varying NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    finished_at timestamp with time zone,
    model text DEFAULT ''::text NOT NULL,
    thinking_level text DEFAULT ''::text NOT NULL,
    stages jsonb DEFAULT '[]'::jsonb NOT NULL,
    current_stage_key text DEFAULT ''::text NOT NULL,
    placement_step_index integer
);


--
-- Name: factory_work_order_queue_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_work_order_queue_items (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    line_id uuid NOT NULL,
    line_dispatch_id uuid NOT NULL,
    step_index integer NOT NULL,
    step_name text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    app_id uuid NOT NULL,
    stage_key text DEFAULT ''::text NOT NULL
);


--
-- Name: factory_work_order_refinement_runs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_work_order_refinement_runs (
    run_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: factory_work_orders; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.factory_work_orders (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    title text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    state character varying(32) DEFAULT 'draft'::character varying NOT NULL,
    result character varying(32) DEFAULT ''::character varying NOT NULL,
    created_by_id uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    source_run_id uuid,
    number bigint NOT NULL,
    status_note jsonb,
    origin_url text,
    origin_label text,
    repository text,
    default_branch text,
    auto_start_line_id uuid,
    mcp_client_id text,
    mcp_client_name text,
    vcs_provider text,
    refinement_model text,
    pending_handoff jsonb,
    labels_revision bigint DEFAULT 0 NOT NULL,
    CONSTRAINT factory_work_orders_number_positive_check CHECK ((number > 0))
);


--
-- Name: files; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.files (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    installation_id text NOT NULL,
    scope character varying(32) NOT NULL,
    organization_id uuid,
    factory_id uuid,
    work_order_id uuid,
    filename text NOT NULL,
    content_type text NOT NULL,
    size_bytes bigint DEFAULT 0 NOT NULL,
    checksum text,
    storage_key text NOT NULL,
    state character varying(32) DEFAULT 'pending'::character varying NOT NULL,
    created_by_id uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    purpose character varying(32) DEFAULT 'attachment'::character varying NOT NULL,
    public_id uuid,
    CONSTRAINT files_purpose_check CHECK (((purpose)::text = ANY ((ARRAY['attachment'::character varying, 'artifact'::character varying])::text[]))),
    CONSTRAINT files_scope_check CHECK (((scope)::text = ANY ((ARRAY['app'::character varying, 'organization'::character varying, 'workspace'::character varying, 'task'::character varying])::text[]))),
    CONSTRAINT files_scope_fks_check CHECK (((((scope)::text = 'app'::text) AND (organization_id IS NULL) AND (factory_id IS NULL) AND (work_order_id IS NULL)) OR (((scope)::text = 'organization'::text) AND (organization_id IS NOT NULL) AND (factory_id IS NULL) AND (work_order_id IS NULL)) OR (((scope)::text = 'workspace'::text) AND (organization_id IS NOT NULL) AND (factory_id IS NOT NULL) AND (work_order_id IS NULL)) OR (((scope)::text = 'task'::text) AND (organization_id IS NOT NULL) AND (factory_id IS NOT NULL) AND (work_order_id IS NOT NULL)))),
    CONSTRAINT files_state_check CHECK (((state)::text = ANY ((ARRAY['pending'::character varying, 'ready'::character varying, 'failed'::character varying])::text[])))
);


--
-- Name: github_app_manifest_attempts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.github_app_manifest_attempts (
    integration_id uuid NOT NULL,
    account_id uuid NOT NULL,
    creation_state text NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    claim_token uuid,
    claim_until timestamp with time zone
);


--
-- Name: group_metadata; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.group_metadata (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    group_name character varying(255) NOT NULL,
    domain_type character varying(50) NOT NULL,
    domain_id character varying(255) NOT NULL,
    display_name character varying(255) NOT NULL,
    description text,
    created_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP,
    updated_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP
);


--
-- Name: hosted_llm_providers; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.hosted_llm_providers (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    provider text NOT NULL,
    enabled boolean DEFAULT false NOT NULL,
    api_key bytea,
    base_url text DEFAULT ''::text NOT NULL,
    allowed_models jsonb DEFAULT '[]'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    management_key bytea,
    CONSTRAINT hosted_llm_providers_known CHECK ((provider = ANY (ARRAY['anthropic'::text, 'openai'::text, 'openrouter'::text])))
);


--
-- Name: hosted_model_call_outcomes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.hosted_model_call_outcomes (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    provider text NOT NULL,
    model text NOT NULL,
    outcome text NOT NULL,
    occurred_at timestamp with time zone NOT NULL,
    runner_task_id text NOT NULL,
    sequence integer NOT NULL,
    CONSTRAINT hosted_model_call_outcomes_outcome_known CHECK ((outcome = ANY (ARRAY['attempt_1'::text, 'attempt_2'::text, 'attempt_3'::text, 'attempt_4'::text, 'error'::text]))),
    CONSTRAINT hosted_model_call_outcomes_provider_known CHECK ((provider = ANY (ARRAY['anthropic'::text, 'openai'::text, 'openrouter'::text])))
);


--
-- Name: hosted_usage_alerts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.hosted_usage_alerts (
    organization_id uuid NOT NULL,
    observed_at timestamp with time zone NOT NULL,
    model_cost_micros bigint NOT NULL,
    model_tokens bigint NOT NULL,
    runner_seconds bigint NOT NULL,
    running_tasks bigint NOT NULL,
    notify_after timestamp with time zone
);


--
-- Name: installation_admin_organization_pins; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.installation_admin_organization_pins (
    account_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    pinned_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);


--
-- Name: installation_github_apps; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.installation_github_apps (
    id integer NOT NULL,
    github_app_id bigint NOT NULL,
    slug character varying(255) NOT NULL,
    encrypted_private_key bytea NOT NULL,
    encrypted_webhook_secret bytea NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT installation_github_apps_singleton CHECK ((id = 1))
);


--
-- Name: installation_license_activations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.installation_license_activations (
    id bigint NOT NULL,
    license_id uuid NOT NULL,
    license_features text[] NOT NULL,
    activated_at timestamp with time zone DEFAULT now() NOT NULL,
    organization_count integer NOT NULL,
    auto_granted boolean DEFAULT false NOT NULL,
    deactivated_at timestamp with time zone,
    deactivation_reason text,
    removed_grants jsonb DEFAULT '[]'::jsonb NOT NULL,
    CONSTRAINT installation_license_activations_closed_check CHECK (((deactivated_at IS NULL) = (deactivation_reason IS NULL))),
    CONSTRAINT installation_license_activations_org_count_check CHECK ((organization_count >= 0)),
    CONSTRAINT installation_license_activations_reason_check CHECK (((deactivation_reason IS NULL) OR (deactivation_reason = ANY (ARRAY['expired'::text, 'revoked'::text, 'removed'::text, 'replaced'::text]))))
);


--
-- Name: installation_license_activations_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.installation_license_activations_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: installation_license_activations_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.installation_license_activations_id_seq OWNED BY public.installation_license_activations.id;


--
-- Name: installation_license_keys; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.installation_license_keys (
    id integer NOT NULL,
    document text NOT NULL,
    version bigint NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT installation_license_keys_singleton CHECK ((id = 1)),
    CONSTRAINT installation_license_keys_version_positive CHECK ((version > 0))
);


--
-- Name: installation_license_revocations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.installation_license_revocations (
    id integer NOT NULL,
    document text NOT NULL,
    version bigint NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT installation_license_revocations_singleton CHECK ((id = 1)),
    CONSTRAINT installation_license_revocations_version_positive CHECK ((version > 0))
);


--
-- Name: installation_licenses; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.installation_licenses (
    id integer NOT NULL,
    encrypted_license bytea NOT NULL,
    installed_by uuid,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    CONSTRAINT installation_licenses_singleton CHECK ((id = 1))
);


--
-- Name: installation_llm_settings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.installation_llm_settings (
    id integer DEFAULT 1 NOT NULL,
    welcome_grant_cents bigint DEFAULT 5000 NOT NULL,
    markup_bps integer DEFAULT 2000 NOT NULL,
    warning_threshold_bps integer DEFAULT 2000 NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    default_hosted_provider text,
    default_hosted_model text,
    credit_purchase_fee_bps integer DEFAULT 0 NOT NULL,
    credit_purchase_fixed_fee_cents bigint DEFAULT 0 NOT NULL,
    CONSTRAINT installation_llm_settings_credit_purchase_fee_range CHECK (((credit_purchase_fee_bps >= 0) AND (credit_purchase_fee_bps < 10000))),
    CONSTRAINT installation_llm_settings_credit_purchase_fixed_fee_non_negativ CHECK ((credit_purchase_fixed_fee_cents >= 0)),
    CONSTRAINT installation_llm_settings_default_model_pair CHECK ((((default_hosted_provider IS NULL) AND (default_hosted_model IS NULL)) OR ((default_hosted_provider = ANY (ARRAY['anthropic'::text, 'openai'::text, 'openrouter'::text])) AND (default_hosted_model IS NOT NULL) AND (btrim(default_hosted_model) <> ''::text)))),
    CONSTRAINT installation_llm_settings_markup_non_negative CHECK ((markup_bps >= 0)),
    CONSTRAINT installation_llm_settings_singleton CHECK ((id = 1)),
    CONSTRAINT installation_llm_settings_warning_range CHECK (((warning_threshold_bps >= 0) AND (warning_threshold_bps <= 10000))),
    CONSTRAINT installation_llm_settings_welcome_non_negative CHECK ((welcome_grant_cents >= 0))
);


--
-- Name: installation_metadata; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.installation_metadata (
    id integer NOT NULL,
    installation_id character varying(64) NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP,
    allow_private_network_access boolean DEFAULT false NOT NULL,
    signups_enabled boolean DEFAULT true NOT NULL,
    owner_setup_step text,
    share_owner_identity boolean DEFAULT false NOT NULL,
    invitation_duration_days integer DEFAULT 7 NOT NULL,
    past_due_grace_days integer DEFAULT 0 NOT NULL,
    CONSTRAINT installation_metadata_invitation_duration_days_check CHECK (((invitation_duration_days >= 1) AND (invitation_duration_days <= 365))),
    CONSTRAINT installation_metadata_past_due_grace_days_check CHECK (((past_due_grace_days >= 0) AND (past_due_grace_days <= 21))),
    CONSTRAINT installation_metadata_singleton CHECK ((id = 1))
);


--
-- Name: linear_webhook_receipts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.linear_webhook_receipts (
    id uuid NOT NULL,
    received_at timestamp with time zone DEFAULT now() NOT NULL,
    integration_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    webhook_id uuid NOT NULL,
    event_type text DEFAULT ''::text NOT NULL,
    action text DEFAULT ''::text NOT NULL,
    issue_identifier text DEFAULT ''::text NOT NULL,
    issue_id text DEFAULT ''::text NOT NULL,
    team_key text DEFAULT ''::text NOT NULL,
    workspace_key text DEFAULT ''::text NOT NULL,
    http_status integer NOT NULL,
    outcome text NOT NULL,
    subscription_count integer DEFAULT 0 NOT NULL,
    task_ids text DEFAULT ''::text NOT NULL,
    delivery_key text DEFAULT ''::text NOT NULL
);


--
-- Name: mcp_oauth_clients; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mcp_oauth_clients (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    client_id text NOT NULL,
    client_name text DEFAULT ''::text NOT NULL,
    redirect_uris jsonb DEFAULT '[]'::jsonb NOT NULL,
    created_at timestamp without time zone NOT NULL,
    provisional_expires_at timestamp with time zone,
    registration_source text
);


--
-- Name: mcp_oauth_codes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mcp_oauth_codes (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    code_hash text NOT NULL,
    client_id text NOT NULL,
    redirect_uri text NOT NULL,
    resource text NOT NULL,
    code_challenge text NOT NULL,
    code_challenge_method text NOT NULL,
    user_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    scopes jsonb DEFAULT '[]'::jsonb NOT NULL,
    expires_at timestamp without time zone NOT NULL,
    created_at timestamp without time zone NOT NULL,
    factory_ids jsonb
);


--
-- Name: mcp_oauth_refresh_tokens; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mcp_oauth_refresh_tokens (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    token_hash text NOT NULL,
    client_id text NOT NULL,
    user_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    resource text NOT NULL,
    scopes jsonb DEFAULT '[]'::jsonb NOT NULL,
    expires_at timestamp without time zone NOT NULL,
    created_at timestamp without time zone NOT NULL,
    factory_ids jsonb,
    mcp_credentials_version bigint DEFAULT 0 NOT NULL
);


--
-- Name: organization_billing_checkouts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_billing_checkouts (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    plan_key text NOT NULL,
    polar_product_id text NOT NULL,
    seats integer,
    state text NOT NULL,
    polar_checkout_id text,
    checkout_url text,
    polar_status text,
    expires_at timestamp with time zone,
    last_error text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    resolved_at timestamp with time zone,
    CONSTRAINT organization_billing_checkouts_resolved_at CHECK (((state = ANY (ARRAY['creating'::text, 'ambiguous'::text, 'open'::text])) = (resolved_at IS NULL))),
    CONSTRAINT organization_billing_checkouts_seats_check CHECK ((seats >= 1)),
    CONSTRAINT organization_billing_checkouts_state CHECK ((state = ANY (ARRAY['creating'::text, 'ambiguous'::text, 'open'::text, 'succeeded'::text, 'expired'::text, 'failed'::text, 'released'::text])))
);


--
-- Name: organization_billing_plans; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_billing_plans (
    organization_id uuid NOT NULL,
    plan text NOT NULL,
    plan_source text DEFAULT ''::text NOT NULL,
    polar_subscription_id text,
    polar_subscription_status text DEFAULT ''::text NOT NULL,
    current_period_start timestamp with time zone,
    current_period_end timestamp with time zone,
    trial_started_at timestamp with time zone,
    trial_ends_at timestamp with time zone,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    cancel_at_period_end boolean DEFAULT false NOT NULL,
    polar_modified_at timestamp with time zone,
    plan_id uuid NOT NULL,
    purchased_seats integer,
    past_due_since timestamp with time zone,
    over_capacity_since timestamp with time zone,
    renewal_seats_scheduled integer,
    renewal_seats_scheduled_at timestamp with time zone,
    CONSTRAINT organization_billing_plans_purchased_seats_check CHECK ((purchased_seats >= 0)),
    CONSTRAINT organization_billing_plans_renewal_seats_scheduled_check CHECK ((renewal_seats_scheduled >= 1)),
    CONSTRAINT organization_billing_plans_source CHECK ((plan_source = ANY (ARRAY[''::text, 'system'::text, 'polar'::text, 'admin'::text])))
);


--
-- Name: organization_byok_model_allowlists; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_byok_model_allowlists (
    organization_id uuid NOT NULL,
    provider text NOT NULL,
    allowed_models jsonb DEFAULT '[]'::jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT organization_byok_model_allowlists_known_provider CHECK ((provider = ANY (ARRAY['anthropic'::text, 'openai'::text, 'openrouter'::text, 'custom'::text])))
);


--
-- Name: organization_domains; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_domains (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    organization_id uuid NOT NULL,
    domain text NOT NULL,
    verification_token text NOT NULL,
    verified_at timestamp with time zone,
    verification_method text,
    verified_by uuid,
    created_by uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT organization_domains_method_check CHECK (((verification_method IS NULL) OR (verification_method = ANY (ARRAY['dns'::text, 'admin'::text]))))
);


--
-- Name: organization_enterprise_features; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_enterprise_features (
    organization_id uuid NOT NULL,
    feature_key text NOT NULL,
    granted_by uuid,
    source text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT organization_enterprise_features_key_check CHECK ((feature_key ~ '^[a-z][a-z0-9_]*$'::text)),
    CONSTRAINT organization_enterprise_features_source_check CHECK ((source = ANY (ARRAY['admin'::text, 'auto_single_org'::text])))
);


--
-- Name: organization_feature_grants; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_feature_grants (
    organization_id uuid NOT NULL,
    feature_key text NOT NULL,
    enabled boolean DEFAULT true NOT NULL
);


--
-- Name: organization_hosted_model_allowlists; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_hosted_model_allowlists (
    organization_id uuid NOT NULL,
    provider text NOT NULL,
    allowed_models jsonb DEFAULT '[]'::jsonb NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT organization_hosted_model_allowlists_known_provider CHECK ((provider = ANY (ARRAY['anthropic'::text, 'openai'::text, 'openrouter'::text])))
);


--
-- Name: organization_invitation_replaced_tokens; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_invitation_replaced_tokens (
    token_hash character varying(64) NOT NULL,
    invitation_id uuid NOT NULL
);


--
-- Name: organization_invitation_sends; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_invitation_sends (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    organization_id uuid NOT NULL,
    email character varying(255) NOT NULL,
    sent_at timestamp with time zone NOT NULL
);


--
-- Name: organization_invitations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_invitations (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    email character varying(255) NOT NULL,
    invited_by uuid NOT NULL,
    state character varying(20) DEFAULT 'pending'::character varying NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP,
    canvas_ids jsonb DEFAULT '[]'::jsonb,
    role character varying(255) DEFAULT 'org_operator'::character varying NOT NULL,
    token_hash character varying(64),
    expires_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    accepted_at timestamp without time zone,
    accepted_by uuid,
    sent_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL
);


--
-- Name: organization_invite_links; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_invite_links (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    token uuid NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP
);


--
-- Name: organization_llm_credit_grants; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_llm_credit_grants (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    kind text NOT NULL,
    amount_micros bigint NOT NULL,
    note text DEFAULT ''::text NOT NULL,
    actor_account_id uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    polar_order_id text,
    polar_refund_id text,
    expires_at timestamp with time zone,
    CONSTRAINT organization_llm_credit_grants_amount_sign CHECK ((((kind = 'topup_refund'::text) AND (amount_micros < 0)) OR ((kind = ANY (ARRAY['trial_adjustment'::text, 'topup_adjustment'::text, 'admin_adjustment'::text, 'included_adjustment'::text])) AND (amount_micros <> 0)) OR ((kind = ANY (ARRAY['welcome'::text, 'admin'::text, 'included'::text, 'topup'::text])) AND (amount_micros > 0)))),
    CONSTRAINT organization_llm_credit_grants_kind CHECK ((kind = ANY (ARRAY['welcome'::text, 'admin'::text, 'included'::text, 'topup'::text, 'topup_refund'::text, 'trial_adjustment'::text, 'topup_adjustment'::text, 'admin_adjustment'::text, 'included_adjustment'::text])))
);


--
-- Name: organization_llm_settings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_llm_settings (
    organization_id uuid NOT NULL,
    markup_bps integer,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    polar_customer_id text,
    CONSTRAINT organization_llm_settings_markup_non_negative CHECK (((markup_bps IS NULL) OR (markup_bps >= 0)))
);


--
-- Name: organization_payment_method_observations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_payment_method_observations (
    organization_id uuid NOT NULL,
    usable boolean NOT NULL,
    read_started_at bigint NOT NULL,
    observed_at timestamp with time zone NOT NULL,
    usable_method_hashes text[] DEFAULT '{}'::text[] NOT NULL,
    transition_id uuid
);


--
-- Name: organization_seat_limit_overrides; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_seat_limit_overrides (
    organization_id uuid NOT NULL,
    seat_limit integer,
    CONSTRAINT organization_seat_limit_overrides_seat_limit_check CHECK ((seat_limit > 0))
);


--
-- Name: organization_seat_purchases; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_seat_purchases (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    user_id uuid,
    polar_subscription_id text NOT NULL,
    from_seats integer NOT NULL,
    to_seats integer NOT NULL,
    status text NOT NULL,
    error_code text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    operation_key text,
    request_fingerprint text,
    period_start timestamp with time zone,
    period_end timestamp with time zone,
    CONSTRAINT organization_seat_purchases_adds_seats CHECK ((to_seats > from_seats)),
    CONSTRAINT organization_seat_purchases_from_seats_check CHECK ((from_seats >= 0)),
    CONSTRAINT organization_seat_purchases_operation_complete CHECK ((((operation_key IS NULL) AND (request_fingerprint IS NULL) AND (period_start IS NULL) AND (period_end IS NULL)) OR ((operation_key IS NOT NULL) AND (request_fingerprint IS NOT NULL) AND (period_start IS NOT NULL) AND (period_end IS NOT NULL)))),
    CONSTRAINT organization_seat_purchases_operation_key_length CHECK (((operation_key IS NULL) OR ((char_length(operation_key) >= 1) AND (char_length(operation_key) <= 128)))),
    CONSTRAINT organization_seat_purchases_status CHECK ((status = ANY (ARRAY['pending'::text, 'succeeded'::text, 'failed'::text, 'action_required'::text, 'unknown'::text])))
);


--
-- Name: organization_suspension_events; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organization_suspension_events (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    account_id uuid NOT NULL,
    action text NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    cancellation_completed_at timestamp with time zone,
    CONSTRAINT organization_suspension_events_action_check CHECK ((action = ANY (ARRAY['suspend'::text, 'reactivate'::text])))
);


--
-- Name: organizations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.organizations (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    name character varying(255) NOT NULL,
    allowed_providers jsonb DEFAULT '[]'::jsonb NOT NULL,
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP,
    deleted_at timestamp without time zone,
    description text DEFAULT ''::text,
    usage_retention_window_days integer DEFAULT 180,
    enabled_experimental_features jsonb DEFAULT '[]'::jsonb NOT NULL,
    slug text NOT NULL,
    created_by_account_id uuid,
    suspended_at timestamp with time zone,
    suspended_by_account_id uuid,
    suspension_reason text DEFAULT ''::text NOT NULL,
    cli_workspace_onboarding jsonb
);


--
-- Name: password_login_attempts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.password_login_attempts (
    id text NOT NULL,
    generation uuid NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    attempt_count integer NOT NULL,
    CONSTRAINT password_login_attempts_attempt_count_check CHECK (((attempt_count >= 0) AND (attempt_count <= 5)))
);


--
-- Name: plan_feature_definitions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.plan_feature_definitions (
    key text NOT NULL,
    label text NOT NULL,
    gated boolean DEFAULT true NOT NULL,
    CONSTRAINT plan_feature_definitions_key_check CHECK ((key ~ '^[a-z][a-z0-9_]*$'::text)),
    CONSTRAINT plan_feature_definitions_label_check CHECK ((btrim(label) <> ''::text))
);


--
-- Name: review_request_publications; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.review_request_publications (
    integration_id uuid NOT NULL,
    key text NOT NULL,
    record jsonb NOT NULL,
    created_at timestamp without time zone DEFAULT now() NOT NULL,
    updated_at timestamp without time zone DEFAULT now() NOT NULL
);


--
-- Name: role_metadata; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.role_metadata (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    role_name character varying(255) NOT NULL,
    domain_type character varying(50) NOT NULL,
    domain_id character varying(255) NOT NULL,
    display_name character varying(255) NOT NULL,
    description text,
    created_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP,
    updated_at timestamp with time zone DEFAULT CURRENT_TIMESTAMP
);


--
-- Name: runner_credentials; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.runner_credentials (
    runner_id uuid NOT NULL,
    access_token_hash text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    revoked_at timestamp with time zone
);


--
-- Name: runner_fleets; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.runner_fleets (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    scope_type character varying(32) NOT NULL,
    scope_id uuid,
    slug text NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    spec jsonb DEFAULT '{}'::jsonb NOT NULL,
    runner_version text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted_at timestamp with time zone,
    CONSTRAINT runner_fleets_runner_version_check CHECK ((runner_version <> ''::text)),
    CONSTRAINT runner_fleets_scope_check CHECK (((((scope_type)::text = 'installation'::text) AND (scope_id IS NULL)) OR (((scope_type)::text = 'organization'::text) AND (scope_id IS NOT NULL)))),
    CONSTRAINT runner_fleets_scope_type_check CHECK (((scope_type)::text = ANY ((ARRAY['installation'::character varying, 'organization'::character varying])::text[]))),
    CONSTRAINT runner_fleets_slug_check CHECK ((slug <> ''::text)),
    CONSTRAINT runner_fleets_spec_check CHECK ((jsonb_typeof(spec) = 'object'::text))
);


--
-- Name: runner_registrations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.runner_registrations (
    jti uuid NOT NULL,
    runner_id uuid NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    consumed_at timestamp with time zone,
    revoked_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: runner_task_log_lifecycles; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.runner_task_log_lifecycles (
    task_id uuid NOT NULL,
    active_store text NOT NULL,
    state character varying(32) DEFAULT 'active'::character varying NOT NULL,
    final_object_key text,
    final_cursor text,
    truncated boolean DEFAULT false NOT NULL,
    cleanup_after timestamp with time zone,
    processing_until timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    redaction_ciphertext bytea,
    CONSTRAINT runner_task_log_lifecycles_active_store_check CHECK ((active_store <> ''::text)),
    CONSTRAINT runner_task_log_lifecycles_state_check CHECK (((state)::text = ANY ((ARRAY['active'::character varying, 'archivable'::character varying, 'archiving'::character varying, 'archived'::character varying])::text[])))
);


--
-- Name: runner_tasks; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.runner_tasks (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    fleet_id uuid NOT NULL,
    runner_id uuid,
    backend character varying(32) NOT NULL,
    state character varying(32) DEFAULT 'queued'::character varying NOT NULL,
    payload_ciphertext bytea,
    result jsonb,
    exit_code integer,
    error_message text,
    completion_hash text,
    cancel_requested_at timestamp with time zone,
    queued_at timestamp with time zone DEFAULT now() NOT NULL,
    reserved_at timestamp with time zone,
    started_at timestamp with time zone,
    finished_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    ready_at timestamp with time zone,
    log_contains_secrets boolean,
    CONSTRAINT runner_tasks_backend_check CHECK (((backend)::text = ANY ((ARRAY['legacy'::character varying, 'integrated'::character varying])::text[]))),
    CONSTRAINT runner_tasks_nonterminal_payload CHECK ((((state)::text = ANY ((ARRAY['succeeded'::character varying, 'failed'::character varying, 'canceled'::character varying, 'lost'::character varying])::text[])) OR (payload_ciphertext IS NOT NULL))),
    CONSTRAINT runner_tasks_state_check CHECK (((state)::text = ANY ((ARRAY['pending'::character varying, 'queued'::character varying, 'reserved'::character varying, 'running'::character varying, 'succeeded'::character varying, 'failed'::character varying, 'canceled'::character varying, 'lost'::character varying])::text[])))
);


--
-- Name: runners; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.runners (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    fleet_id uuid NOT NULL,
    state character varying(32) DEFAULT 'pending'::character varying NOT NULL,
    runner_version text NOT NULL,
    ephemeral boolean DEFAULT false NOT NULL,
    creation_idempotency_key text,
    creation_request_hash text,
    registered_at timestamp with time zone,
    last_seen_at timestamp with time zone,
    current_connection_id uuid,
    termination_reason text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    terminated_at timestamp with time zone,
    tags jsonb DEFAULT '{}'::jsonb NOT NULL,
    os text DEFAULT ''::text NOT NULL,
    arch text DEFAULT ''::text NOT NULL,
    hostname text DEFAULT ''::text NOT NULL,
    ip text DEFAULT ''::text NOT NULL,
    provider_deleted_at timestamp with time zone,
    CONSTRAINT runners_creation_idempotency_check CHECK ((((creation_idempotency_key IS NULL) AND (creation_request_hash IS NULL)) OR ((creation_idempotency_key IS NOT NULL) AND (creation_request_hash IS NOT NULL)))),
    CONSTRAINT runners_provider_deleted_check CHECK (((provider_deleted_at IS NULL) OR ((state)::text = 'terminated'::text))),
    CONSTRAINT runners_state_check CHECK (((state)::text = ANY ((ARRAY['pending'::character varying, 'idle'::character varying, 'busy'::character varying, 'terminated'::character varying])::text[]))),
    CONSTRAINT runners_termination_check CHECK (((((state)::text = 'terminated'::text) AND (terminated_at IS NOT NULL)) OR (((state)::text <> 'terminated'::text) AND (terminated_at IS NULL))))
);


--
-- Name: schema_migrations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.schema_migrations (
    version bigint NOT NULL,
    dirty boolean NOT NULL
);


--
-- Name: scim_tokens; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.scim_tokens (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    connection_id uuid NOT NULL,
    token_hash text NOT NULL,
    description text,
    created_by uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    last_used_at timestamp with time zone,
    revoked_at timestamp with time zone
);


--
-- Name: secrets; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.secrets (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    name character varying(128) NOT NULL,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    created_by uuid NOT NULL,
    provider character varying(64) NOT NULL,
    data bytea NOT NULL,
    domain_type character varying(64) NOT NULL,
    domain_id character varying(64) NOT NULL
);


--
-- Name: sentry_app_install_grants; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sentry_app_install_grants (
    installation_uuid text NOT NULL,
    code_digest text NOT NULL,
    organization_slug text DEFAULT ''::text NOT NULL,
    access_token bytea,
    refresh_token bytea,
    token_expires_at text DEFAULT ''::text NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    claimed_integration_id text
);


--
-- Name: sentry_webhook_receipts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sentry_webhook_receipts (
    id uuid NOT NULL,
    received_at timestamp with time zone DEFAULT now() NOT NULL,
    hook_resource text DEFAULT ''::text NOT NULL,
    action text DEFAULT ''::text NOT NULL,
    installation_uuid text DEFAULT ''::text NOT NULL,
    organization_slug text DEFAULT ''::text NOT NULL,
    project_slug text DEFAULT ''::text NOT NULL,
    issue_id text DEFAULT ''::text NOT NULL,
    issue_short_id text DEFAULT ''::text NOT NULL,
    http_status integer NOT NULL,
    outcome text NOT NULL,
    integration_count integer DEFAULT 0 NOT NULL,
    task_ids text DEFAULT ''::text NOT NULL
);


--
-- Name: sso_connections; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sso_connections (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    organization_id uuid NOT NULL,
    protocol text NOT NULL,
    preset text DEFAULT 'generic'::text NOT NULL,
    display_name text NOT NULL,
    status text DEFAULT 'draft'::text NOT NULL,
    enforcement text DEFAULT 'optional'::text NOT NULL,
    allow_owner_bypass boolean DEFAULT true NOT NULL,
    jit_enabled boolean DEFAULT true NOT NULL,
    default_role text DEFAULT 'org_operator'::text NOT NULL,
    max_session_age_seconds integer DEFAULT 86400 NOT NULL,
    idp_logout_enabled boolean DEFAULT false NOT NULL,
    config jsonb DEFAULT '{}'::jsonb NOT NULL,
    client_secret bytea,
    last_tested_at timestamp with time zone,
    last_test_result jsonb,
    created_by uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT sso_connections_enforcement_check CHECK ((enforcement = ANY (ARRAY['optional'::text, 'required'::text]))),
    CONSTRAINT sso_connections_preset_check CHECK ((preset = ANY (ARRAY['okta'::text, 'entra'::text, 'generic'::text]))),
    CONSTRAINT sso_connections_protocol_check CHECK ((protocol = 'oidc'::text)),
    CONSTRAINT sso_connections_session_age_check CHECK (((max_session_age_seconds >= 900) AND (max_session_age_seconds <= 604800))),
    CONSTRAINT sso_connections_status_check CHECK ((status = ANY (ARRAY['draft'::text, 'active'::text, 'disabled'::text])))
);


--
-- Name: sso_identities; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sso_identities (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    connection_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    account_id uuid NOT NULL,
    user_id uuid,
    subject text,
    idp_subject text,
    external_id text,
    scim_user_name text,
    email text NOT NULL,
    name text,
    active boolean DEFAULT true NOT NULL,
    provisioned_by text NOT NULL,
    idp_session_id text,
    id_token bytea,
    last_login_at timestamp with time zone,
    sessions_revoked_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT sso_identities_provisioned_by_check CHECK ((provisioned_by = ANY (ARRAY['jit'::text, 'scim'::text])))
);


--
-- Name: sso_identity_sessions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sso_identity_sessions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    connection_id uuid NOT NULL,
    identity_id uuid NOT NULL,
    idp_session_id text NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    revoked_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: sso_logout_replays; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sso_logout_replays (
    connection_id uuid NOT NULL,
    jti text NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    namespace text DEFAULT 'universal_logout'::text NOT NULL
);


--
-- Name: task_chat_attachments; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_chat_attachments (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    message_id uuid NOT NULL,
    file_id uuid NOT NULL,
    filename text DEFAULT ''::text NOT NULL,
    content_type text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: task_chat_messages; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_chat_messages (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    chat_id uuid NOT NULL,
    sequence bigint NOT NULL,
    kind text NOT NULL,
    author_user_id uuid,
    author_run_id uuid,
    text text DEFAULT ''::text NOT NULL,
    data jsonb DEFAULT '{}'::jsonb NOT NULL,
    delivered boolean DEFAULT false NOT NULL,
    source_message_id uuid,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: task_chat_run_requests; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_chat_run_requests (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    chat_id uuid NOT NULL,
    request_id text NOT NULL,
    payload_hash text NOT NULL,
    automation_id text DEFAULT ''::text NOT NULL,
    canvas_id uuid,
    run_id uuid,
    instructions text DEFAULT ''::text NOT NULL,
    revision jsonb,
    acting_user_id uuid,
    origin_message_id uuid,
    action_message_id uuid,
    status text DEFAULT ''::text NOT NULL,
    result jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    initial_result jsonb
);


--
-- Name: task_chats; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_chats (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid NOT NULL,
    work_order_id uuid NOT NULL,
    state text DEFAULT 'idle'::text NOT NULL,
    canvas_id uuid,
    canvas_run_id uuid,
    wait_state text DEFAULT ''::text NOT NULL,
    wait_kind text DEFAULT ''::text NOT NULL,
    wait_message_id uuid,
    heartbeat_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: usage_price_book_rates; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.usage_price_book_rates (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    version text NOT NULL,
    usage_kind text NOT NULL,
    match_key text NOT NULL,
    match_mode text NOT NULL,
    input_cents_per_million bigint DEFAULT 0 NOT NULL,
    output_cents_per_million bigint DEFAULT 0 NOT NULL,
    cache_read_cents_per_million bigint DEFAULT 0 NOT NULL,
    cache_write_cents_per_million bigint DEFAULT 0 NOT NULL,
    reasoning_cents_per_million bigint DEFAULT 0 NOT NULL,
    micros_per_second bigint DEFAULT 0 NOT NULL,
    provider text DEFAULT ''::text NOT NULL,
    CONSTRAINT usage_price_book_rates_match_mode_check CHECK ((match_mode = ANY (ARRAY['exact'::text, 'prefix'::text, 'family'::text]))),
    CONSTRAINT usage_price_book_rates_usage_kind_check CHECK ((usage_kind = ANY (ARRAY['model'::text, 'compute'::text])))
);


--
-- Name: usage_price_books; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.usage_price_books (
    version text NOT NULL,
    effective_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    is_current boolean DEFAULT false NOT NULL
);


--
-- Name: user_api_tokens; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.user_api_tokens (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    user_id uuid NOT NULL,
    name text NOT NULL,
    token_hash text NOT NULL,
    created_at timestamp without time zone DEFAULT now() NOT NULL,
    last_used_at timestamp without time zone
);


--
-- Name: user_canvas_preferences; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.user_canvas_preferences (
    organization_id uuid NOT NULL,
    user_id uuid NOT NULL,
    canvas_id uuid NOT NULL,
    starred_at timestamp without time zone,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL
);


--
-- Name: user_last_locations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.user_last_locations (
    organization_id uuid NOT NULL,
    user_id uuid NOT NULL,
    path text NOT NULL,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL
);


--
-- Name: user_notification_settings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.user_notification_settings (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    user_id uuid NOT NULL,
    workspace_scope character varying(50) DEFAULT 'all'::character varying NOT NULL,
    workspace_filters jsonb DEFAULT '[]'::jsonb NOT NULL,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    event_types jsonb DEFAULT '[]'::jsonb NOT NULL,
    browser_workspace_scope character varying(50) DEFAULT 'none'::character varying NOT NULL,
    browser_workspace_filters jsonb DEFAULT '[]'::jsonb NOT NULL,
    browser_event_types jsonb DEFAULT '[]'::jsonb NOT NULL,
    browser_show_while_viewing boolean DEFAULT true NOT NULL
);


--
-- Name: users; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.users (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    account_id uuid,
    name character varying(255),
    email character varying(255),
    created_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP,
    updated_at timestamp without time zone DEFAULT CURRENT_TIMESTAMP,
    deleted_at timestamp without time zone,
    organization_id uuid NOT NULL,
    token_hash character varying(250),
    type character varying(50) DEFAULT 'human'::character varying NOT NULL,
    description text,
    created_by uuid,
    api_key_expires_at timestamp without time zone,
    api_key_canvas_ids jsonb DEFAULT '[]'::jsonb NOT NULL,
    is_owner boolean DEFAULT false NOT NULL,
    provisioned_by text,
    mcp_credentials_version bigint DEFAULT 0 NOT NULL,
    CONSTRAINT users_provisioned_by_check CHECK ((provisioned_by = ANY (ARRAY['jit'::text, 'scim'::text])))
);


--
-- Name: vcs_provider_catalog_schedules; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.vcs_provider_catalog_schedules (
    provider text NOT NULL,
    next_reconcile_at timestamp with time zone NOT NULL,
    next_sweep_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: vcs_provider_install_request_refreshes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.vcs_provider_install_request_refreshes (
    provider text NOT NULL,
    refresh_until timestamp with time zone NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: vcs_provider_install_requests; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.vcs_provider_install_requests (
    provider text NOT NULL,
    request_id bigint NOT NULL,
    account_id bigint,
    account_login text DEFAULT ''::text NOT NULL,
    account_type text DEFAULT ''::text NOT NULL,
    requester_id bigint NOT NULL,
    requester_login text DEFAULT ''::text NOT NULL,
    requested_at timestamp with time zone NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: vcs_provider_installation_reconcile_jobs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.vcs_provider_installation_reconcile_jobs (
    provider text NOT NULL,
    installation_id bigint NOT NULL,
    run_at timestamp with time zone NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    locked_at timestamp with time zone,
    last_error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: vcs_provider_installation_reconcile_requesters; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.vcs_provider_installation_reconcile_requesters (
    provider text NOT NULL,
    installation_id bigint NOT NULL,
    organization_id uuid NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: vcs_provider_installations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.vcs_provider_installations (
    provider text NOT NULL,
    installation_id bigint NOT NULL,
    account_id bigint,
    account_login text DEFAULT ''::text NOT NULL,
    account_type text DEFAULT ''::text NOT NULL,
    html_url text DEFAULT ''::text NOT NULL,
    repository_selection text DEFAULT ''::text NOT NULL,
    suspended_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: vcs_provider_integration_bindings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.vcs_provider_integration_bindings (
    integration_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    provider text NOT NULL,
    installation_id bigint NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: vcs_provider_integration_repositories; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.vcs_provider_integration_repositories (
    integration_id uuid NOT NULL,
    provider text NOT NULL,
    repository_id bigint NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: vcs_provider_reconcile_jobs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.vcs_provider_reconcile_jobs (
    provider text NOT NULL,
    run_at timestamp with time zone NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    locked_at timestamp with time zone,
    last_error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: vcs_provider_repositories; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.vcs_provider_repositories (
    provider text NOT NULL,
    repository_id bigint NOT NULL,
    installation_id bigint NOT NULL,
    full_name text NOT NULL,
    private boolean DEFAULT false NOT NULL,
    default_branch text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    collaborators_synced_at timestamp with time zone,
    CONSTRAINT vcs_provider_repositories_full_name_present CHECK ((btrim(full_name) <> ''::text))
);


--
-- Name: vcs_provider_repository_collaborators; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.vcs_provider_repository_collaborators (
    provider text NOT NULL,
    repository_id bigint NOT NULL,
    provider_user_id bigint NOT NULL,
    provider_login text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: vcs_provider_repository_sync_jobs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.vcs_provider_repository_sync_jobs (
    provider text NOT NULL,
    repository_id bigint NOT NULL,
    run_at timestamp with time zone NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    locked_at timestamp with time zone,
    last_error text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    priority smallint DEFAULT 0 NOT NULL
);


--
-- Name: webhooks; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.webhooks (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    state character varying(32) NOT NULL,
    secret bytea NOT NULL,
    configuration jsonb DEFAULT '{}'::jsonb NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    deleted_at timestamp without time zone,
    retry_count integer DEFAULT 0 NOT NULL,
    max_retries integer DEFAULT 3 NOT NULL,
    app_installation_id uuid,
    organization_id uuid,
    factory_id uuid,
    name text
);


--
-- Name: workflow_events; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workflow_events (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    workflow_id uuid NOT NULL,
    node_id character varying(128),
    channel character varying(64),
    data jsonb NOT NULL,
    state character varying(32) NOT NULL,
    execution_id uuid,
    created_at timestamp without time zone NOT NULL,
    custom_name text,
    run_id uuid NOT NULL,
    dedup_key text,
    source_run_id uuid
);


--
-- Name: workflow_node_execution_kvs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workflow_node_execution_kvs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    execution_id uuid NOT NULL,
    key text NOT NULL,
    value text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    workflow_id uuid NOT NULL,
    node_id character varying(128) NOT NULL
);


--
-- Name: workflow_node_executions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workflow_node_executions (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    workflow_id uuid NOT NULL,
    node_id character varying(128) NOT NULL,
    root_event_id uuid,
    event_id uuid,
    previous_execution_id uuid,
    state character varying(32) NOT NULL,
    result character varying(32),
    result_reason character varying(128),
    result_message text,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    configuration jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    cancelled_by uuid,
    run_id uuid NOT NULL,
    cancelled_at timestamp without time zone,
    queue_name character varying(256)
);


--
-- Name: workflow_node_queue_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workflow_node_queue_items (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    workflow_id uuid NOT NULL,
    node_id character varying(128) NOT NULL,
    root_event_id uuid,
    event_id uuid,
    created_at timestamp without time zone NOT NULL,
    run_id uuid NOT NULL,
    queue_name character varying(256)
);


--
-- Name: workflow_node_requests; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workflow_node_requests (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    workflow_id uuid NOT NULL,
    execution_id uuid,
    state character varying(32) NOT NULL,
    type character varying(32) NOT NULL,
    spec jsonb NOT NULL,
    run_at timestamp without time zone NOT NULL,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    node_id character varying(128) NOT NULL
);


--
-- Name: workflow_nodes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workflow_nodes (
    workflow_id uuid NOT NULL,
    node_id character varying(128) NOT NULL,
    name character varying(128) NOT NULL,
    state character varying(32) NOT NULL,
    type character varying(32) NOT NULL,
    ref jsonb NOT NULL,
    configuration jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    webhook_id uuid,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    "position" jsonb DEFAULT '{}'::jsonb NOT NULL,
    is_collapsed boolean DEFAULT false NOT NULL,
    deleted_at timestamp with time zone,
    app_installation_id uuid,
    state_reason text,
    concurrency_key text,
    concurrency_max integer,
    CONSTRAINT workflow_nodes_concurrency_max_check CHECK ((concurrency_max >= 1))
);


--
-- Name: workflow_runs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workflow_runs (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    workflow_id uuid NOT NULL,
    state character varying(32) NOT NULL,
    result character varying(32),
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    finished_at timestamp without time zone,
    version_id uuid NOT NULL,
    cancelled_at timestamp without time zone,
    cancelled_by uuid,
    node_id character varying(128),
    parent_run_id uuid,
    parent_workflow_id uuid,
    parent_execution_id uuid,
    callbacks jsonb DEFAULT '[]'::jsonb NOT NULL,
    input jsonb DEFAULT '{}'::jsonb NOT NULL,
    errors jsonb DEFAULT '[]'::jsonb NOT NULL,
    factory_context jsonb
);


--
-- Name: workflow_staged_files; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workflow_staged_files (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    base_version_id uuid NOT NULL,
    organization_id uuid NOT NULL,
    path text NOT NULL,
    content text DEFAULT ''::text NOT NULL,
    deleted boolean DEFAULT false NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    user_id uuid NOT NULL,
    workflow_id uuid NOT NULL
);


--
-- Name: workflow_versions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workflow_versions (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    workflow_id uuid NOT NULL,
    owner_id uuid,
    nodes jsonb DEFAULT '[]'::jsonb NOT NULL,
    edges jsonb DEFAULT '[]'::jsonb NOT NULL,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    console_panels jsonb DEFAULT '[]'::jsonb NOT NULL,
    console_layout jsonb DEFAULT '[]'::jsonb NOT NULL,
    commit_sha character varying(40) DEFAULT ''::character varying NOT NULL,
    commit_message text DEFAULT ''::text NOT NULL
);


--
-- Name: workflows; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workflows (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    name character varying(128) NOT NULL,
    created_at timestamp without time zone NOT NULL,
    updated_at timestamp without time zone NOT NULL,
    created_by uuid,
    deleted_at timestamp without time zone,
    live_version_id uuid NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    factory_id uuid,
    column_key text,
    display_column_key text DEFAULT ''::text NOT NULL
);


--
-- Name: workspace_templates; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workspace_templates (
    handle text NOT NULL,
    description text NOT NULL,
    repository text NOT NULL,
    sha text NOT NULL,
    manifest_path text NOT NULL,
    files jsonb NOT NULL
);


--
-- Name: workspace_usage_events; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workspace_usage_events (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    organization_id uuid NOT NULL,
    factory_id uuid,
    work_order_id uuid,
    line_id uuid,
    line_dispatch_id uuid,
    work_order_execution_id uuid,
    canvas_run_id uuid NOT NULL,
    node_execution_id uuid NOT NULL,
    node_id text NOT NULL,
    provider text NOT NULL,
    model text NOT NULL,
    usage_kind text DEFAULT 'model'::text NOT NULL,
    funding_source text DEFAULT 'byok'::text NOT NULL,
    input_tokens bigint DEFAULT 0 NOT NULL,
    output_tokens bigint DEFAULT 0 NOT NULL,
    cache_read_tokens bigint DEFAULT 0 NOT NULL,
    cache_write_tokens bigint DEFAULT 0 NOT NULL,
    reasoning_tokens bigint DEFAULT 0 NOT NULL,
    total_tokens bigint DEFAULT 0 NOT NULL,
    cost_micros bigint DEFAULT 0 NOT NULL,
    currency text DEFAULT 'usd'::text NOT NULL,
    price_book_version text NOT NULL,
    idempotency_key text NOT NULL,
    occurred_at timestamp with time zone DEFAULT now() NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    provider_cost_micros bigint DEFAULT 0 NOT NULL,
    duration_seconds bigint DEFAULT 0 NOT NULL,
    machine_type text DEFAULT ''::text NOT NULL,
    fleet_id text DEFAULT ''::text NOT NULL,
    CONSTRAINT workspace_usage_events_compute_shape CHECK (((usage_kind <> 'compute'::text) OR ((machine_type <> ''::text) AND (duration_seconds >= 0)))),
    CONSTRAINT workspace_usage_events_usage_kind_known CHECK ((usage_kind = ANY (ARRAY['model'::text, 'compute'::text])))
);


--
-- Name: casbin_rule id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.casbin_rule ALTER COLUMN id SET DEFAULT nextval('public.casbin_rule_id_seq'::regclass);


--
-- Name: installation_license_activations id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.installation_license_activations ALTER COLUMN id SET DEFAULT nextval('public.installation_license_activations_id_seq'::regclass);


--
-- Name: account_abuse_events account_abuse_events_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_abuse_events
    ADD CONSTRAINT account_abuse_events_pkey PRIMARY KEY (id);


--
-- Name: account_abuse_states account_abuse_states_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_abuse_states
    ADD CONSTRAINT account_abuse_states_pkey PRIMARY KEY (account_id);


--
-- Name: account_linked_accounts account_linked_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_linked_accounts
    ADD CONSTRAINT account_linked_accounts_pkey PRIMARY KEY (id);


--
-- Name: account_magic_codes account_magic_codes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_magic_codes
    ADD CONSTRAINT account_magic_codes_pkey PRIMARY KEY (id);


--
-- Name: account_password_auth account_password_auth_account_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_password_auth
    ADD CONSTRAINT account_password_auth_account_id_key UNIQUE (account_id);


--
-- Name: account_password_auth account_password_auth_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_password_auth
    ADD CONSTRAINT account_password_auth_pkey PRIMARY KEY (id);


--
-- Name: account_providers account_providers_account_id_provider_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_providers
    ADD CONSTRAINT account_providers_account_id_provider_key UNIQUE (account_id, provider);


--
-- Name: account_providers account_providers_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_providers
    ADD CONSTRAINT account_providers_pkey PRIMARY KEY (id);


--
-- Name: account_providers account_providers_provider_provider_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_providers
    ADD CONSTRAINT account_providers_provider_provider_id_key UNIQUE (provider, provider_id);


--
-- Name: accounts accounts_email_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.accounts
    ADD CONSTRAINT accounts_email_key UNIQUE (email);


--
-- Name: accounts accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.accounts
    ADD CONSTRAINT accounts_pkey PRIMARY KEY (id);


--
-- Name: app_installation_requests app_installation_requests_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.app_installation_requests
    ADD CONSTRAINT app_installation_requests_pkey PRIMARY KEY (id);


--
-- Name: app_installation_secrets app_installation_secrets_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.app_installation_secrets
    ADD CONSTRAINT app_installation_secrets_pkey PRIMARY KEY (id);


--
-- Name: app_installation_subscriptions app_installation_subscription_installation_id_workflow_id_n_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.app_installation_subscriptions
    ADD CONSTRAINT app_installation_subscription_installation_id_workflow_id_n_key UNIQUE (installation_id, workflow_id, node_id);


--
-- Name: app_installation_subscriptions app_installation_subscriptions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.app_installation_subscriptions
    ADD CONSTRAINT app_installation_subscriptions_pkey PRIMARY KEY (id);


--
-- Name: app_installations app_installations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.app_installations
    ADD CONSTRAINT app_installations_pkey PRIMARY KEY (id);


--
-- Name: app_messages app_messages_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.app_messages
    ADD CONSTRAINT app_messages_pkey PRIMARY KEY (id);


--
-- Name: application_encryption_keys application_encryption_keys_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.application_encryption_keys
    ADD CONSTRAINT application_encryption_keys_pkey PRIMARY KEY (id);


--
-- Name: application_encryption_migrations application_encryption_migrations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.application_encryption_migrations
    ADD CONSTRAINT application_encryption_migrations_pkey PRIMARY KEY (id);


--
-- Name: automations_as_code automations_as_code_organization_id_artifact_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.automations_as_code
    ADD CONSTRAINT automations_as_code_organization_id_artifact_id_key UNIQUE (organization_id, artifact_id);


--
-- Name: automations_as_code automations_as_code_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.automations_as_code
    ADD CONSTRAINT automations_as_code_pkey PRIMARY KEY (id);


--
-- Name: billing_plans billing_plans_key_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.billing_plans
    ADD CONSTRAINT billing_plans_key_key UNIQUE (key);


--
-- Name: billing_plans billing_plans_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.billing_plans
    ADD CONSTRAINT billing_plans_pkey PRIMARY KEY (id);


--
-- Name: billing_plans billing_plans_polar_product_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.billing_plans
    ADD CONSTRAINT billing_plans_polar_product_id_key UNIQUE (polar_product_id);


--
-- Name: bitbucket_forge_installations bitbucket_forge_installations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.bitbucket_forge_installations
    ADD CONSTRAINT bitbucket_forge_installations_pkey PRIMARY KEY (installation_id);


--
-- Name: built_in_automation_resets built_in_automation_resets_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.built_in_automation_resets
    ADD CONSTRAINT built_in_automation_resets_pkey PRIMARY KEY (template_id);


--
-- Name: canvas_memories canvas_memories_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.canvas_memories
    ADD CONSTRAINT canvas_memories_pkey PRIMARY KEY (id);


--
-- Name: canvas_subscriptions canvas_subscriptions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.canvas_subscriptions
    ADD CONSTRAINT canvas_subscriptions_pkey PRIMARY KEY (source_canvas_id, target_canvas_id, target_node_id);


--
-- Name: casbin_rule casbin_rule_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.casbin_rule
    ADD CONSTRAINT casbin_rule_pkey PRIMARY KEY (id);


--
-- Name: cli_device_sessions cli_device_sessions_device_hash_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cli_device_sessions
    ADD CONSTRAINT cli_device_sessions_device_hash_key UNIQUE (device_hash);


--
-- Name: cli_device_sessions cli_device_sessions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cli_device_sessions
    ADD CONSTRAINT cli_device_sessions_pkey PRIMARY KEY (id);


--
-- Name: cli_device_sessions cli_device_sessions_refresh_token_hash_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cli_device_sessions
    ADD CONSTRAINT cli_device_sessions_refresh_token_hash_key UNIQUE (refresh_token_hash);


--
-- Name: cli_device_sessions cli_device_sessions_token_hash_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cli_device_sessions
    ADD CONSTRAINT cli_device_sessions_token_hash_key UNIQUE (token_hash);


--
-- Name: cli_refresh_tokens cli_refresh_tokens_access_hash_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cli_refresh_tokens
    ADD CONSTRAINT cli_refresh_tokens_access_hash_key UNIQUE (access_hash);


--
-- Name: cli_refresh_tokens cli_refresh_tokens_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cli_refresh_tokens
    ADD CONSTRAINT cli_refresh_tokens_pkey PRIMARY KEY (hash);


--
-- Name: cli_workspace_onboardings cli_workspace_onboardings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cli_workspace_onboardings
    ADD CONSTRAINT cli_workspace_onboardings_pkey PRIMARY KEY (id);


--
-- Name: credit_packs credit_packs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.credit_packs
    ADD CONSTRAINT credit_packs_pkey PRIMARY KEY (id);


--
-- Name: cursor_connections cursor_connections_member; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cursor_connections
    ADD CONSTRAINT cursor_connections_member UNIQUE (organization_id, owner_user_id);


--
-- Name: cursor_connections cursor_connections_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cursor_connections
    ADD CONSTRAINT cursor_connections_pkey PRIMARY KEY (id);


--
-- Name: cursor_login_attempt_ids cursor_login_attempt_ids_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cursor_login_attempt_ids
    ADD CONSTRAINT cursor_login_attempt_ids_pkey PRIMARY KEY (organization_id, owner_user_id, attempt_id);


--
-- Name: data_migrations data_migrations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.data_migrations
    ADD CONSTRAINT data_migrations_pkey PRIMARY KEY (version);


--
-- Name: datadog_webhook_receipts datadog_webhook_receipts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.datadog_webhook_receipts
    ADD CONSTRAINT datadog_webhook_receipts_pkey PRIMARY KEY (id);


--
-- Name: email_settings email_settings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.email_settings
    ADD CONSTRAINT email_settings_pkey PRIMARY KEY (id);


--
-- Name: email_settings email_settings_provider_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.email_settings
    ADD CONSTRAINT email_settings_provider_key UNIQUE (provider);


--
-- Name: factories factories_organization_id_name_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factories
    ADD CONSTRAINT factories_organization_id_name_key UNIQUE (organization_id, name);


--
-- Name: factories factories_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factories
    ADD CONSTRAINT factories_pkey PRIMARY KEY (id);


--
-- Name: factories factories_public_badge_token_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factories
    ADD CONSTRAINT factories_public_badge_token_key UNIQUE (public_badge_token);


--
-- Name: factory_agent_resource_secrets factory_agent_resource_secrets_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_agent_resource_secrets
    ADD CONSTRAINT factory_agent_resource_secrets_pkey PRIMARY KEY (id);


--
-- Name: factory_agent_resources factory_agent_resources_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_agent_resources
    ADD CONSTRAINT factory_agent_resources_pkey PRIMARY KEY (id);


--
-- Name: factory_assignment_rotations factory_assignment_rotations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_assignment_rotations
    ADD CONSTRAINT factory_assignment_rotations_pkey PRIMARY KEY (factory_id, purpose);


--
-- Name: factory_claude_connections factory_claude_connections_organization_owner_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_claude_connections
    ADD CONSTRAINT factory_claude_connections_organization_owner_key UNIQUE (organization_id, owner_user_id);


--
-- Name: factory_claude_connections factory_claude_connections_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_claude_connections
    ADD CONSTRAINT factory_claude_connections_pkey PRIMARY KEY (id);


--
-- Name: factory_claude_run_leases factory_claude_run_leases_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_claude_run_leases
    ADD CONSTRAINT factory_claude_run_leases_pkey PRIMARY KEY (task_id);


--
-- Name: factory_codex_connections factory_codex_connections_organization_owner_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_codex_connections
    ADD CONSTRAINT factory_codex_connections_organization_owner_key UNIQUE (organization_id, owner_user_id);


--
-- Name: factory_codex_connections factory_codex_connections_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_codex_connections
    ADD CONSTRAINT factory_codex_connections_pkey PRIMARY KEY (id);


--
-- Name: factory_codex_leases factory_codex_leases_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_codex_leases
    ADD CONSTRAINT factory_codex_leases_pkey PRIMARY KEY (id);


--
-- Name: factory_codex_leases factory_codex_leases_task_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_codex_leases
    ADD CONSTRAINT factory_codex_leases_task_key UNIQUE (connection_id, task_id);


--
-- Name: factory_configuration_automations factory_configuration_automations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_configuration_automations
    ADD CONSTRAINT factory_configuration_automations_pkey PRIMARY KEY (factory_id, line_id, stage_key, manifest_id);


--
-- Name: factory_configuration_sources factory_configuration_sources_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_configuration_sources
    ADD CONSTRAINT factory_configuration_sources_pkey PRIMARY KEY (factory_id);


--
-- Name: factory_configuration_sources factory_configuration_sources_service_actor_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_configuration_sources
    ADD CONSTRAINT factory_configuration_sources_service_actor_id_key UNIQUE (service_actor_id);


--
-- Name: factory_configuration_sync_attempts factory_configuration_sync_attempts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_configuration_sync_attempts
    ADD CONSTRAINT factory_configuration_sync_attempts_pkey PRIMARY KEY (id);


--
-- Name: factory_configuration_webhook_deliveries factory_configuration_webhook_deliveries_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_configuration_webhook_deliveries
    ADD CONSTRAINT factory_configuration_webhook_deliveries_pkey PRIMARY KEY (webhook_id, delivery);


--
-- Name: factory_cursor_run_leases factory_cursor_run_leases_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_cursor_run_leases
    ADD CONSTRAINT factory_cursor_run_leases_pkey PRIMARY KEY (task_id);


--
-- Name: factory_cursor_run_leases factory_cursor_run_leases_stream_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_cursor_run_leases
    ADD CONSTRAINT factory_cursor_run_leases_stream_id_key UNIQUE (stream_id);


--
-- Name: factory_intakes factory_intakes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_intakes
    ADD CONSTRAINT factory_intakes_pkey PRIMARY KEY (id);


--
-- Name: factory_lines factory_lines_factory_id_name_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_lines
    ADD CONSTRAINT factory_lines_factory_id_name_key UNIQUE (factory_id, name);


--
-- Name: factory_lines factory_lines_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_lines
    ADD CONSTRAINT factory_lines_pkey PRIMARY KEY (id);


--
-- Name: factory_llm_model_allowlists factory_llm_model_allowlists_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_llm_model_allowlists
    ADD CONSTRAINT factory_llm_model_allowlists_pkey PRIMARY KEY (factory_id, provider, funding_source);


--
-- Name: factory_planning_session_activities factory_planning_session_activities_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_planning_session_activities
    ADD CONSTRAINT factory_planning_session_activities_pkey PRIMARY KEY (id);


--
-- Name: factory_planning_session_messages factory_planning_session_messages_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_planning_session_messages
    ADD CONSTRAINT factory_planning_session_messages_pkey PRIMARY KEY (id);


--
-- Name: factory_planning_session_work_orders factory_planning_session_work_orders_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_planning_session_work_orders
    ADD CONSTRAINT factory_planning_session_work_orders_pkey PRIMARY KEY (session_id, work_order_id);


--
-- Name: factory_planning_sessions factory_planning_sessions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_planning_sessions
    ADD CONSTRAINT factory_planning_sessions_pkey PRIMARY KEY (id);


--
-- Name: factory_pr_feedback_handlers factory_pr_feedback_handlers_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pr_feedback_handlers
    ADD CONSTRAINT factory_pr_feedback_handlers_pkey PRIMARY KEY (id);


--
-- Name: factory_pull_request_revisions factory_pull_request_revisions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pull_request_revisions
    ADD CONSTRAINT factory_pull_request_revisions_pkey PRIMARY KEY (id);


--
-- Name: factory_pull_request_runs factory_pull_request_runs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pull_request_runs
    ADD CONSTRAINT factory_pull_request_runs_pkey PRIMARY KEY (pull_request_id, run_id);


--
-- Name: factory_pull_requests factory_pull_requests_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pull_requests
    ADD CONSTRAINT factory_pull_requests_pkey PRIMARY KEY (id);


--
-- Name: factory_run_assignments factory_run_assignments_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_run_assignments
    ADD CONSTRAINT factory_run_assignments_pkey PRIMARY KEY (run_id, purpose);


--
-- Name: factory_task_labels factory_task_labels_factory_id_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_task_labels
    ADD CONSTRAINT factory_task_labels_factory_id_id_key UNIQUE (factory_id, id);


--
-- Name: factory_task_labels factory_task_labels_factory_id_normalized_name_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_task_labels
    ADD CONSTRAINT factory_task_labels_factory_id_normalized_name_key UNIQUE (factory_id, normalized_name);


--
-- Name: factory_task_labels factory_task_labels_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_task_labels
    ADD CONSTRAINT factory_task_labels_pkey PRIMARY KEY (id);


--
-- Name: factory_velocity_repository_merges factory_velocity_repository_merges_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_velocity_repository_merges
    ADD CONSTRAINT factory_velocity_repository_merges_pkey PRIMARY KEY (id);


--
-- Name: factory_velocity_syncs factory_velocity_syncs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_velocity_syncs
    ADD CONSTRAINT factory_velocity_syncs_pkey PRIMARY KEY (factory_id, scope_repository);


--
-- Name: factory_work_order_artifact_versions factory_work_order_artifact_versions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_artifact_versions
    ADD CONSTRAINT factory_work_order_artifact_versions_pkey PRIMARY KEY (id);


--
-- Name: factory_work_order_artifacts factory_work_order_artifacts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_artifacts
    ADD CONSTRAINT factory_work_order_artifacts_pkey PRIMARY KEY (id);


--
-- Name: factory_work_order_assignees factory_work_order_assignees_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_assignees
    ADD CONSTRAINT factory_work_order_assignees_pkey PRIMARY KEY (work_order_id, user_id);


--
-- Name: factory_work_order_attached_runs factory_work_order_attached_runs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_attached_runs
    ADD CONSTRAINT factory_work_order_attached_runs_pkey PRIMARY KEY (work_order_id, run_id);


--
-- Name: factory_work_order_checks factory_work_order_checks_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_checks
    ADD CONSTRAINT factory_work_order_checks_pkey PRIMARY KEY (id);


--
-- Name: factory_work_order_comment_mentions factory_work_order_comment_mentions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_comment_mentions
    ADD CONSTRAINT factory_work_order_comment_mentions_pkey PRIMARY KEY (comment_id, user_id);


--
-- Name: factory_work_order_comments factory_work_order_comments_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_comments
    ADD CONSTRAINT factory_work_order_comments_pkey PRIMARY KEY (id);


--
-- Name: factory_work_order_events factory_work_order_events_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_events
    ADD CONSTRAINT factory_work_order_events_pkey PRIMARY KEY (id);


--
-- Name: factory_work_order_executions factory_work_order_executions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_executions
    ADD CONSTRAINT factory_work_order_executions_pkey PRIMARY KEY (id);


--
-- Name: factory_work_order_executions factory_work_order_executions_run_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_executions
    ADD CONSTRAINT factory_work_order_executions_run_id_key UNIQUE (run_id);


--
-- Name: factory_work_order_labels factory_work_order_labels_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_labels
    ADD CONSTRAINT factory_work_order_labels_pkey PRIMARY KEY (work_order_id, label_id);


--
-- Name: factory_work_order_line_dispatches factory_work_order_line_dispatches_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_line_dispatches
    ADD CONSTRAINT factory_work_order_line_dispatches_pkey PRIMARY KEY (id);


--
-- Name: factory_work_order_queue_items factory_work_order_queue_items_line_dispatch_step_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_queue_items
    ADD CONSTRAINT factory_work_order_queue_items_line_dispatch_step_key UNIQUE (line_dispatch_id, step_index);


--
-- Name: factory_work_order_queue_items factory_work_order_queue_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_queue_items
    ADD CONSTRAINT factory_work_order_queue_items_pkey PRIMARY KEY (id);


--
-- Name: factory_work_order_refinement_runs factory_work_order_refinement_runs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_refinement_runs
    ADD CONSTRAINT factory_work_order_refinement_runs_pkey PRIMARY KEY (run_id);


--
-- Name: factory_work_orders factory_work_orders_factory_id_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_orders
    ADD CONSTRAINT factory_work_orders_factory_id_id_key UNIQUE (factory_id, id);


--
-- Name: factory_work_orders factory_work_orders_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_orders
    ADD CONSTRAINT factory_work_orders_pkey PRIMARY KEY (id);


--
-- Name: files files_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.files
    ADD CONSTRAINT files_pkey PRIMARY KEY (id);


--
-- Name: files files_storage_key_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.files
    ADD CONSTRAINT files_storage_key_key UNIQUE (storage_key);


--
-- Name: github_app_manifest_attempts github_app_manifest_attempts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.github_app_manifest_attempts
    ADD CONSTRAINT github_app_manifest_attempts_pkey PRIMARY KEY (integration_id);


--
-- Name: group_metadata group_metadata_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.group_metadata
    ADD CONSTRAINT group_metadata_pkey PRIMARY KEY (id);


--
-- Name: hosted_llm_providers hosted_llm_providers_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.hosted_llm_providers
    ADD CONSTRAINT hosted_llm_providers_pkey PRIMARY KEY (id);


--
-- Name: hosted_llm_providers hosted_llm_providers_provider_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.hosted_llm_providers
    ADD CONSTRAINT hosted_llm_providers_provider_key UNIQUE (provider);


--
-- Name: hosted_model_call_outcomes hosted_model_call_outcomes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.hosted_model_call_outcomes
    ADD CONSTRAINT hosted_model_call_outcomes_pkey PRIMARY KEY (id);


--
-- Name: hosted_model_call_outcomes hosted_model_call_outcomes_task_sequence_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.hosted_model_call_outcomes
    ADD CONSTRAINT hosted_model_call_outcomes_task_sequence_key UNIQUE (runner_task_id, sequence);


--
-- Name: hosted_usage_alerts hosted_usage_alerts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.hosted_usage_alerts
    ADD CONSTRAINT hosted_usage_alerts_pkey PRIMARY KEY (organization_id);


--
-- Name: factory_pull_request_runs idx_factory_pull_request_runs_run_unique; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pull_request_runs
    ADD CONSTRAINT idx_factory_pull_request_runs_run_unique UNIQUE (run_id);


--
-- Name: installation_admin_organization_pins installation_admin_organization_pins_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.installation_admin_organization_pins
    ADD CONSTRAINT installation_admin_organization_pins_pkey PRIMARY KEY (account_id, organization_id);


--
-- Name: installation_github_apps installation_github_apps_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.installation_github_apps
    ADD CONSTRAINT installation_github_apps_pkey PRIMARY KEY (id);


--
-- Name: installation_license_activations installation_license_activations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.installation_license_activations
    ADD CONSTRAINT installation_license_activations_pkey PRIMARY KEY (id);


--
-- Name: installation_license_keys installation_license_keys_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.installation_license_keys
    ADD CONSTRAINT installation_license_keys_pkey PRIMARY KEY (id);


--
-- Name: installation_license_revocations installation_license_revocations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.installation_license_revocations
    ADD CONSTRAINT installation_license_revocations_pkey PRIMARY KEY (id);


--
-- Name: installation_licenses installation_licenses_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.installation_licenses
    ADD CONSTRAINT installation_licenses_pkey PRIMARY KEY (id);


--
-- Name: installation_llm_settings installation_llm_settings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.installation_llm_settings
    ADD CONSTRAINT installation_llm_settings_pkey PRIMARY KEY (id);


--
-- Name: installation_metadata installation_metadata_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.installation_metadata
    ADD CONSTRAINT installation_metadata_pkey PRIMARY KEY (id);


--
-- Name: linear_webhook_receipts linear_webhook_receipts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.linear_webhook_receipts
    ADD CONSTRAINT linear_webhook_receipts_pkey PRIMARY KEY (id);


--
-- Name: mcp_oauth_clients mcp_oauth_clients_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mcp_oauth_clients
    ADD CONSTRAINT mcp_oauth_clients_pkey PRIMARY KEY (id);


--
-- Name: mcp_oauth_codes mcp_oauth_codes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mcp_oauth_codes
    ADD CONSTRAINT mcp_oauth_codes_pkey PRIMARY KEY (id);


--
-- Name: mcp_oauth_refresh_tokens mcp_oauth_refresh_tokens_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mcp_oauth_refresh_tokens
    ADD CONSTRAINT mcp_oauth_refresh_tokens_pkey PRIMARY KEY (id);


--
-- Name: organization_billing_checkouts organization_billing_checkouts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_billing_checkouts
    ADD CONSTRAINT organization_billing_checkouts_pkey PRIMARY KEY (id);


--
-- Name: organization_billing_plans organization_billing_plans_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_billing_plans
    ADD CONSTRAINT organization_billing_plans_pkey PRIMARY KEY (organization_id);


--
-- Name: organization_byok_model_allowlists organization_byok_model_allowlists_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_byok_model_allowlists
    ADD CONSTRAINT organization_byok_model_allowlists_pkey PRIMARY KEY (organization_id, provider);


--
-- Name: organization_domains organization_domains_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_domains
    ADD CONSTRAINT organization_domains_pkey PRIMARY KEY (id);


--
-- Name: organization_enterprise_features organization_enterprise_features_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_enterprise_features
    ADD CONSTRAINT organization_enterprise_features_pkey PRIMARY KEY (organization_id, feature_key);


--
-- Name: organization_feature_grants organization_feature_grants_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_feature_grants
    ADD CONSTRAINT organization_feature_grants_pkey PRIMARY KEY (organization_id, feature_key);


--
-- Name: organization_hosted_model_allowlists organization_hosted_model_allowlists_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_hosted_model_allowlists
    ADD CONSTRAINT organization_hosted_model_allowlists_pkey PRIMARY KEY (organization_id, provider);


--
-- Name: organization_invitation_replaced_tokens organization_invitation_replaced_tokens_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_invitation_replaced_tokens
    ADD CONSTRAINT organization_invitation_replaced_tokens_pkey PRIMARY KEY (token_hash);


--
-- Name: organization_invitation_sends organization_invitation_sends_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_invitation_sends
    ADD CONSTRAINT organization_invitation_sends_pkey PRIMARY KEY (id);


--
-- Name: organization_invitations organization_invitations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_invitations
    ADD CONSTRAINT organization_invitations_pkey PRIMARY KEY (id);


--
-- Name: organization_invitations organization_invitations_token_hash_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_invitations
    ADD CONSTRAINT organization_invitations_token_hash_key UNIQUE (token_hash);


--
-- Name: organization_invite_links organization_invite_links_organization_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_invite_links
    ADD CONSTRAINT organization_invite_links_organization_id_key UNIQUE (organization_id);


--
-- Name: organization_invite_links organization_invite_links_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_invite_links
    ADD CONSTRAINT organization_invite_links_pkey PRIMARY KEY (id);


--
-- Name: organization_invite_links organization_invite_links_token_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_invite_links
    ADD CONSTRAINT organization_invite_links_token_key UNIQUE (token);


--
-- Name: organization_llm_credit_grants organization_llm_credit_grants_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_llm_credit_grants
    ADD CONSTRAINT organization_llm_credit_grants_pkey PRIMARY KEY (id);


--
-- Name: organization_llm_settings organization_llm_settings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_llm_settings
    ADD CONSTRAINT organization_llm_settings_pkey PRIMARY KEY (organization_id);


--
-- Name: organization_payment_method_observations organization_payment_method_observations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_payment_method_observations
    ADD CONSTRAINT organization_payment_method_observations_pkey PRIMARY KEY (organization_id);


--
-- Name: organization_seat_limit_overrides organization_seat_limit_overrides_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_seat_limit_overrides
    ADD CONSTRAINT organization_seat_limit_overrides_pkey PRIMARY KEY (organization_id);


--
-- Name: organization_seat_purchases organization_seat_purchases_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_seat_purchases
    ADD CONSTRAINT organization_seat_purchases_pkey PRIMARY KEY (id);


--
-- Name: organization_suspension_events organization_suspension_events_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_suspension_events
    ADD CONSTRAINT organization_suspension_events_pkey PRIMARY KEY (id);


--
-- Name: organizations organizations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organizations
    ADD CONSTRAINT organizations_pkey PRIMARY KEY (id);


--
-- Name: password_login_attempts password_login_attempts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.password_login_attempts
    ADD CONSTRAINT password_login_attempts_pkey PRIMARY KEY (id);


--
-- Name: plan_feature_definitions plan_feature_definitions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plan_feature_definitions
    ADD CONSTRAINT plan_feature_definitions_pkey PRIMARY KEY (key);


--
-- Name: review_request_publications review_request_publications_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.review_request_publications
    ADD CONSTRAINT review_request_publications_pkey PRIMARY KEY (integration_id, key);


--
-- Name: role_metadata role_metadata_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.role_metadata
    ADD CONSTRAINT role_metadata_pkey PRIMARY KEY (id);


--
-- Name: runner_credentials runner_credentials_access_token_hash_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runner_credentials
    ADD CONSTRAINT runner_credentials_access_token_hash_key UNIQUE (access_token_hash);


--
-- Name: runner_credentials runner_credentials_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runner_credentials
    ADD CONSTRAINT runner_credentials_pkey PRIMARY KEY (runner_id);


--
-- Name: runner_fleets runner_fleets_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runner_fleets
    ADD CONSTRAINT runner_fleets_pkey PRIMARY KEY (id);


--
-- Name: runner_registrations runner_registrations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runner_registrations
    ADD CONSTRAINT runner_registrations_pkey PRIMARY KEY (jti);


--
-- Name: runner_task_log_lifecycles runner_task_log_lifecycles_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runner_task_log_lifecycles
    ADD CONSTRAINT runner_task_log_lifecycles_pkey PRIMARY KEY (task_id);


--
-- Name: runner_tasks runner_tasks_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runner_tasks
    ADD CONSTRAINT runner_tasks_pkey PRIMARY KEY (id);


--
-- Name: runners runners_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runners
    ADD CONSTRAINT runners_pkey PRIMARY KEY (id);


--
-- Name: schema_migrations schema_migrations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.schema_migrations
    ADD CONSTRAINT schema_migrations_pkey PRIMARY KEY (version);


--
-- Name: scim_tokens scim_tokens_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scim_tokens
    ADD CONSTRAINT scim_tokens_pkey PRIMARY KEY (id);


--
-- Name: scim_tokens scim_tokens_token_hash_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scim_tokens
    ADD CONSTRAINT scim_tokens_token_hash_key UNIQUE (token_hash);


--
-- Name: secrets secrets_domain_id_name_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.secrets
    ADD CONSTRAINT secrets_domain_id_name_key UNIQUE (domain_type, domain_id, name);


--
-- Name: secrets secrets_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.secrets
    ADD CONSTRAINT secrets_pkey PRIMARY KEY (id);


--
-- Name: sentry_app_install_grants sentry_app_install_grants_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sentry_app_install_grants
    ADD CONSTRAINT sentry_app_install_grants_pkey PRIMARY KEY (installation_uuid);


--
-- Name: sentry_webhook_receipts sentry_webhook_receipts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sentry_webhook_receipts
    ADD CONSTRAINT sentry_webhook_receipts_pkey PRIMARY KEY (id);


--
-- Name: sso_connections sso_connections_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_connections
    ADD CONSTRAINT sso_connections_pkey PRIMARY KEY (id);


--
-- Name: sso_identities sso_identities_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_identities
    ADD CONSTRAINT sso_identities_pkey PRIMARY KEY (id);


--
-- Name: sso_identity_sessions sso_identity_sessions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_identity_sessions
    ADD CONSTRAINT sso_identity_sessions_pkey PRIMARY KEY (id);


--
-- Name: sso_logout_replays sso_logout_replays_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_logout_replays
    ADD CONSTRAINT sso_logout_replays_pkey PRIMARY KEY (connection_id, namespace, jti);


--
-- Name: task_chat_attachments task_chat_attachments_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_chat_attachments
    ADD CONSTRAINT task_chat_attachments_pkey PRIMARY KEY (id);


--
-- Name: task_chat_messages task_chat_messages_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_chat_messages
    ADD CONSTRAINT task_chat_messages_pkey PRIMARY KEY (id);


--
-- Name: task_chat_run_requests task_chat_run_requests_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_chat_run_requests
    ADD CONSTRAINT task_chat_run_requests_pkey PRIMARY KEY (id);


--
-- Name: task_chats task_chats_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_chats
    ADD CONSTRAINT task_chats_pkey PRIMARY KEY (id);


--
-- Name: group_metadata uq_group_metadata_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.group_metadata
    ADD CONSTRAINT uq_group_metadata_key UNIQUE (group_name, domain_type, domain_id);


--
-- Name: role_metadata uq_role_metadata_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.role_metadata
    ADD CONSTRAINT uq_role_metadata_key UNIQUE (role_name, domain_type, domain_id);


--
-- Name: usage_price_book_rates usage_price_book_rates_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.usage_price_book_rates
    ADD CONSTRAINT usage_price_book_rates_pkey PRIMARY KEY (id);


--
-- Name: usage_price_book_rates usage_price_book_rates_version_kind_provider_key_mode_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.usage_price_book_rates
    ADD CONSTRAINT usage_price_book_rates_version_kind_provider_key_mode_key UNIQUE (version, usage_kind, provider, match_key, match_mode);


--
-- Name: usage_price_books usage_price_books_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.usage_price_books
    ADD CONSTRAINT usage_price_books_pkey PRIMARY KEY (version);


--
-- Name: user_api_tokens user_api_tokens_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_api_tokens
    ADD CONSTRAINT user_api_tokens_pkey PRIMARY KEY (id);


--
-- Name: user_canvas_preferences user_canvas_preferences_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_canvas_preferences
    ADD CONSTRAINT user_canvas_preferences_pkey PRIMARY KEY (organization_id, user_id, canvas_id);


--
-- Name: user_last_locations user_last_locations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_last_locations
    ADD CONSTRAINT user_last_locations_pkey PRIMARY KEY (organization_id, user_id);


--
-- Name: user_notification_settings user_notification_settings_organization_id_user_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_notification_settings
    ADD CONSTRAINT user_notification_settings_organization_id_user_id_key UNIQUE (organization_id, user_id);


--
-- Name: user_notification_settings user_notification_settings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_notification_settings
    ADD CONSTRAINT user_notification_settings_pkey PRIMARY KEY (id);


--
-- Name: users users_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_pkey PRIMARY KEY (id);


--
-- Name: vcs_provider_catalog_schedules vcs_provider_catalog_schedules_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_catalog_schedules
    ADD CONSTRAINT vcs_provider_catalog_schedules_pkey PRIMARY KEY (provider);


--
-- Name: vcs_provider_install_request_refreshes vcs_provider_install_request_refreshes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_install_request_refreshes
    ADD CONSTRAINT vcs_provider_install_request_refreshes_pkey PRIMARY KEY (provider);


--
-- Name: vcs_provider_install_requests vcs_provider_install_requests_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_install_requests
    ADD CONSTRAINT vcs_provider_install_requests_pkey PRIMARY KEY (provider, request_id);


--
-- Name: vcs_provider_installation_reconcile_jobs vcs_provider_installation_reconcile_jobs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_installation_reconcile_jobs
    ADD CONSTRAINT vcs_provider_installation_reconcile_jobs_pkey PRIMARY KEY (provider, installation_id);


--
-- Name: vcs_provider_installation_reconcile_requesters vcs_provider_installation_reconcile_requesters_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_installation_reconcile_requesters
    ADD CONSTRAINT vcs_provider_installation_reconcile_requesters_pkey PRIMARY KEY (provider, installation_id, organization_id);


--
-- Name: vcs_provider_installations vcs_provider_installations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_installations
    ADD CONSTRAINT vcs_provider_installations_pkey PRIMARY KEY (provider, installation_id);


--
-- Name: vcs_provider_integration_bindings vcs_provider_integration_bindings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_integration_bindings
    ADD CONSTRAINT vcs_provider_integration_bindings_pkey PRIMARY KEY (integration_id);


--
-- Name: vcs_provider_integration_repositories vcs_provider_integration_repositories_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_integration_repositories
    ADD CONSTRAINT vcs_provider_integration_repositories_pkey PRIMARY KEY (integration_id, provider, repository_id);


--
-- Name: vcs_provider_reconcile_jobs vcs_provider_reconcile_jobs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_reconcile_jobs
    ADD CONSTRAINT vcs_provider_reconcile_jobs_pkey PRIMARY KEY (provider);


--
-- Name: vcs_provider_repositories vcs_provider_repositories_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_repositories
    ADD CONSTRAINT vcs_provider_repositories_pkey PRIMARY KEY (provider, repository_id);


--
-- Name: vcs_provider_repository_collaborators vcs_provider_repository_collaborators_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_repository_collaborators
    ADD CONSTRAINT vcs_provider_repository_collaborators_pkey PRIMARY KEY (provider, repository_id, provider_user_id);


--
-- Name: vcs_provider_repository_sync_jobs vcs_provider_repository_sync_jobs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_repository_sync_jobs
    ADD CONSTRAINT vcs_provider_repository_sync_jobs_pkey PRIMARY KEY (provider, repository_id);


--
-- Name: webhooks webhooks_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.webhooks
    ADD CONSTRAINT webhooks_pkey PRIMARY KEY (id);


--
-- Name: workflow_events workflow_events_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_events
    ADD CONSTRAINT workflow_events_pkey PRIMARY KEY (id);


--
-- Name: workflow_node_execution_kvs workflow_node_execution_kvs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_execution_kvs
    ADD CONSTRAINT workflow_node_execution_kvs_pkey PRIMARY KEY (id);


--
-- Name: workflow_node_requests workflow_node_execution_requests_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_requests
    ADD CONSTRAINT workflow_node_execution_requests_pkey PRIMARY KEY (id);


--
-- Name: workflow_node_executions workflow_node_executions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_executions
    ADD CONSTRAINT workflow_node_executions_pkey PRIMARY KEY (id);


--
-- Name: workflow_node_queue_items workflow_node_queue_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_queue_items
    ADD CONSTRAINT workflow_node_queue_items_pkey PRIMARY KEY (id);


--
-- Name: workflow_nodes workflow_nodes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_nodes
    ADD CONSTRAINT workflow_nodes_pkey PRIMARY KEY (workflow_id, node_id);


--
-- Name: workflow_runs workflow_runs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_runs
    ADD CONSTRAINT workflow_runs_pkey PRIMARY KEY (id);


--
-- Name: workflow_staged_files workflow_staged_files_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_staged_files
    ADD CONSTRAINT workflow_staged_files_pkey PRIMARY KEY (id);


--
-- Name: workflow_staged_files workflow_staged_files_workflow_user_path_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_staged_files
    ADD CONSTRAINT workflow_staged_files_workflow_user_path_key UNIQUE (workflow_id, user_id, path);


--
-- Name: workflow_versions workflow_versions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_versions
    ADD CONSTRAINT workflow_versions_pkey PRIMARY KEY (id);


--
-- Name: workflows workflows_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflows
    ADD CONSTRAINT workflows_pkey PRIMARY KEY (id);


--
-- Name: workspace_templates workspace_templates_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workspace_templates
    ADD CONSTRAINT workspace_templates_pkey PRIMARY KEY (handle);


--
-- Name: workspace_usage_events workspace_usage_events_idempotency_key_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workspace_usage_events
    ADD CONSTRAINT workspace_usage_events_idempotency_key_key UNIQUE (idempotency_key);


--
-- Name: workspace_usage_events workspace_usage_events_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workspace_usage_events
    ADD CONSTRAINT workspace_usage_events_pkey PRIMARY KEY (id);


--
-- Name: account_abuse_events_account; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX account_abuse_events_account ON public.account_abuse_events USING btree (account_id, created_at);


--
-- Name: account_abuse_events_pending; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX account_abuse_events_pending ON public.account_abuse_events USING btree (notify_after) WHERE (notify_after IS NOT NULL);


--
-- Name: application_encryption_keys_one_active; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX application_encryption_keys_one_active ON public.application_encryption_keys USING btree ((1)) WHERE (state = 'active'::text);


--
-- Name: application_encryption_migrations_unfinished; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX application_encryption_migrations_unfinished ON public.application_encryption_migrations USING btree ((1)) WHERE (state = ANY (ARRAY['pending'::text, 'running'::text, 'auditing'::text]));


--
-- Name: automations_as_code_factory_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX automations_as_code_factory_id_idx ON public.automations_as_code USING btree (factory_id);


--
-- Name: bitbucket_forge_installations_workspace_uuid_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX bitbucket_forge_installations_workspace_uuid_idx ON public.bitbucket_forge_installations USING btree (workspace_uuid);


--
-- Name: cli_workspace_onboardings_account; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX cli_workspace_onboardings_account ON public.cli_workspace_onboardings USING btree (account_id);


--
-- Name: cli_workspace_onboardings_expiry; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX cli_workspace_onboardings_expiry ON public.cli_workspace_onboardings USING btree (expires_at, id);


--
-- Name: cli_workspace_onboardings_organization; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX cli_workspace_onboardings_organization ON public.cli_workspace_onboardings USING btree (organization_id);


--
-- Name: cli_workspace_onboardings_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX cli_workspace_onboardings_session ON public.cli_workspace_onboardings USING btree (session_id);


--
-- Name: credit_packs_polar_product_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX credit_packs_polar_product_id_idx ON public.credit_packs USING btree (polar_product_id) WHERE (deleted_at IS NULL);


--
-- Name: cursor_login_attempt_ids_owner_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX cursor_login_attempt_ids_owner_idx ON public.cursor_login_attempt_ids USING btree (owner_user_id);


--
-- Name: factories_organization_id_key_active_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX factories_organization_id_key_active_key ON public.factories USING btree (organization_id, key) WHERE (deleted_at IS NULL);


--
-- Name: factories_url_id_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX factories_url_id_key ON public.factories USING btree (url_id);


--
-- Name: factory_claude_connections_owner_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX factory_claude_connections_owner_idx ON public.factory_claude_connections USING btree (owner_user_id);


--
-- Name: factory_claude_run_leases_connection_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX factory_claude_run_leases_connection_idx ON public.factory_claude_run_leases USING btree (connection_id);


--
-- Name: factory_codex_connections_revocation_pending_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX factory_codex_connections_revocation_pending_idx ON public.factory_codex_connections USING btree (revocation_pending_at) WHERE (revocation_pending_at IS NOT NULL);


--
-- Name: factory_codex_leases_factory_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX factory_codex_leases_factory_idx ON public.factory_codex_leases USING btree (factory_id) WHERE (factory_id IS NOT NULL);


--
-- Name: factory_codex_leases_login_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX factory_codex_leases_login_idx ON public.factory_codex_leases USING btree (connection_id) WHERE ((purpose)::text = 'login'::text);


--
-- Name: factory_codex_leases_secret_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX factory_codex_leases_secret_idx ON public.factory_codex_leases USING btree (secret_hash) WHERE (secret_hash <> ''::text);


--
-- Name: factory_codex_leases_task_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX factory_codex_leases_task_idx ON public.factory_codex_leases USING btree (task_id);


--
-- Name: factory_configuration_automations_canvas_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX factory_configuration_automations_canvas_id ON public.factory_configuration_automations USING btree (canvas_id);


--
-- Name: factory_configuration_automations_manifest_id_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX factory_configuration_automations_manifest_id_key ON public.factory_configuration_automations USING btree (factory_id, manifest_id);


--
-- Name: factory_configuration_sources_bitbucket_push; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX factory_configuration_sources_bitbucket_push ON public.factory_configuration_sources USING btree (installation_external_id, repository_external_id, branch) WHERE (enabled AND (provider = 'bitbucket'::text));


--
-- Name: factory_configuration_sources_push; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX factory_configuration_sources_push ON public.factory_configuration_sources USING btree (installation_id, repository_id, branch) WHERE enabled;


--
-- Name: factory_configuration_sources_work; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX factory_configuration_sources_work ON public.factory_configuration_sources USING btree (run_at) WHERE enabled;


--
-- Name: factory_configuration_sync_attempts_workspace; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX factory_configuration_sync_attempts_workspace ON public.factory_configuration_sync_attempts USING btree (factory_id, started_at DESC);


--
-- Name: factory_configuration_webhook_deliveries_created_at_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX factory_configuration_webhook_deliveries_created_at_idx ON public.factory_configuration_webhook_deliveries USING btree (created_at);


--
-- Name: factory_cursor_run_leases_connection_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX factory_cursor_run_leases_connection_idx ON public.factory_cursor_run_leases USING btree (connection_id);


--
-- Name: factory_run_assignments_factory_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX factory_run_assignments_factory_id_idx ON public.factory_run_assignments USING btree (factory_id);


--
-- Name: factory_work_order_artifact_versions_artifact_version_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX factory_work_order_artifact_versions_artifact_version_key ON public.factory_work_order_artifact_versions USING btree (artifact_id, version);


--
-- Name: factory_work_order_artifact_versions_run_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX factory_work_order_artifact_versions_run_id_idx ON public.factory_work_order_artifact_versions USING btree (run_id) WHERE (run_id IS NOT NULL);


--
-- Name: factory_work_order_labels_label_id_work_order_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX factory_work_order_labels_label_id_work_order_id_idx ON public.factory_work_order_labels USING btree (label_id, work_order_id);


--
-- Name: factory_work_orders_factory_id_number_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX factory_work_orders_factory_id_number_key ON public.factory_work_orders USING btree (factory_id, number);


--
-- Name: files_public_id_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX files_public_id_unique ON public.files USING btree (public_id) WHERE (public_id IS NOT NULL);


--
-- Name: hosted_usage_alerts_pending; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX hosted_usage_alerts_pending ON public.hosted_usage_alerts USING btree (notify_after) WHERE (notify_after IS NOT NULL);


--
-- Name: idx_account_linked_accounts_account_provider_identity; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_account_linked_accounts_account_provider_identity ON public.account_linked_accounts USING btree (account_id, provider, provider_id);


--
-- Name: idx_account_linked_accounts_active_provider; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_account_linked_accounts_active_provider ON public.account_linked_accounts USING btree (account_id, provider) WHERE active;


--
-- Name: idx_account_linked_accounts_provider_username; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_account_linked_accounts_provider_username ON public.account_linked_accounts USING btree (provider, lower((username)::text));


--
-- Name: idx_account_magic_codes_email; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_account_magic_codes_email ON public.account_magic_codes USING btree (email);


--
-- Name: idx_account_magic_codes_email_code_hash; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_account_magic_codes_email_code_hash ON public.account_magic_codes USING btree (email, code_hash);


--
-- Name: idx_account_password_auth_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_account_password_auth_account_id ON public.account_password_auth USING btree (account_id);


--
-- Name: idx_account_providers_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_account_providers_account_id ON public.account_providers USING btree (account_id);


--
-- Name: idx_account_providers_provider; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_account_providers_provider ON public.account_providers USING btree (provider);


--
-- Name: idx_app_installation_requests_installation_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_app_installation_requests_installation_id ON public.app_installation_requests USING btree (app_installation_id);


--
-- Name: idx_app_installation_requests_state_run_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_app_installation_requests_state_run_at ON public.app_installation_requests USING btree (state, run_at) WHERE ((state)::text = 'pending'::text);


--
-- Name: idx_app_installation_secrets_installation_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_app_installation_secrets_installation_id ON public.app_installation_secrets USING btree (installation_id);


--
-- Name: idx_app_installation_secrets_organization_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_app_installation_secrets_organization_id ON public.app_installation_secrets USING btree (organization_id);


--
-- Name: idx_app_installation_subscriptions_installation; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_app_installation_subscriptions_installation ON public.app_installation_subscriptions USING btree (installation_id);


--
-- Name: idx_app_installation_subscriptions_node; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_app_installation_subscriptions_node ON public.app_installation_subscriptions USING btree (workflow_id, node_id);


--
-- Name: idx_app_installation_subscriptions_workflow; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_app_installation_subscriptions_workflow ON public.app_installation_subscriptions USING btree (workflow_id);


--
-- Name: idx_app_installations_deleted_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_app_installations_deleted_at ON public.app_installations USING btree (deleted_at);


--
-- Name: idx_app_installations_org_name_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_app_installations_org_name_unique ON public.app_installations USING btree (organization_id, installation_name);


--
-- Name: idx_app_installations_organization_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_app_installations_organization_id ON public.app_installations USING btree (organization_id);


--
-- Name: idx_app_messages_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_app_messages_created_at ON public.app_messages USING btree (created_at);


--
-- Name: idx_canvas_memories_canvas_namespace; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_canvas_memories_canvas_namespace ON public.canvas_memories USING btree (canvas_id, namespace);


--
-- Name: idx_canvas_subscriptions_target; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_canvas_subscriptions_target ON public.canvas_subscriptions USING btree (target_canvas_id, target_node_id);


--
-- Name: idx_casbin_rule; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_casbin_rule ON public.casbin_rule USING btree (ptype, v0, v1, v2, v3, v4, v5);


--
-- Name: idx_casbin_rule_ptype; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_casbin_rule_ptype ON public.casbin_rule USING btree (ptype);


--
-- Name: idx_casbin_rule_v0; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_casbin_rule_v0 ON public.casbin_rule USING btree (v0);


--
-- Name: idx_casbin_rule_v1; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_casbin_rule_v1 ON public.casbin_rule USING btree (v1);


--
-- Name: idx_casbin_rule_v2; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_casbin_rule_v2 ON public.casbin_rule USING btree (v2);


--
-- Name: idx_cli_device_sessions_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_cli_device_sessions_account_id ON public.cli_device_sessions USING btree (account_id);


--
-- Name: idx_cli_device_sessions_expiry; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_cli_device_sessions_expiry ON public.cli_device_sessions USING btree (COALESCE(refresh_token_expires_at, session_expires_at, expires_at), id);


--
-- Name: idx_cli_device_sessions_start_rate; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_cli_device_sessions_start_rate ON public.cli_device_sessions USING btree (started_from, created_at);


--
-- Name: idx_cli_refresh_tokens_expiry; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_cli_refresh_tokens_expiry ON public.cli_refresh_tokens USING btree (GREATEST(retain_until, retry_until), hash);


--
-- Name: idx_cli_refresh_tokens_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_cli_refresh_tokens_session ON public.cli_refresh_tokens USING btree (session_id);


--
-- Name: idx_datadog_webhook_receipts_received_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_datadog_webhook_receipts_received_at ON public.datadog_webhook_receipts USING btree (received_at DESC);


--
-- Name: idx_factories_deleted_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factories_deleted_at ON public.factories USING btree (deleted_at);


--
-- Name: idx_factories_organization_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factories_organization_id ON public.factories USING btree (organization_id);


--
-- Name: idx_factory_agent_resource_secrets_resource_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_agent_resource_secrets_resource_name ON public.factory_agent_resource_secrets USING btree (resource_id, name);


--
-- Name: idx_factory_agent_resources_factory_kind; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_agent_resources_factory_kind ON public.factory_agent_resources USING btree (factory_id, kind);


--
-- Name: idx_factory_agent_resources_factory_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_agent_resources_factory_name ON public.factory_agent_resources USING btree (factory_id, name);


--
-- Name: idx_factory_agent_resources_oauth_pending_state; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_agent_resources_oauth_pending_state ON public.factory_agent_resources USING btree (oauth_pending_state) WHERE (oauth_pending_state <> ''::text);


--
-- Name: idx_factory_intakes_canvas_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_intakes_canvas_id ON public.factory_intakes USING btree (canvas_id);


--
-- Name: idx_factory_intakes_factory_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_intakes_factory_id ON public.factory_intakes USING btree (factory_id);


--
-- Name: idx_factory_lines_factory_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_lines_factory_id ON public.factory_lines USING btree (factory_id);


--
-- Name: idx_factory_planning_session_activities_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_planning_session_activities_session ON public.factory_planning_session_activities USING btree (session_id, started_at, id);


--
-- Name: idx_factory_planning_session_messages_activity; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_planning_session_messages_activity ON public.factory_planning_session_messages USING btree (activity_id) WHERE (activity_id IS NOT NULL);


--
-- Name: idx_factory_planning_session_messages_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_planning_session_messages_session ON public.factory_planning_session_messages USING btree (session_id, created_at);


--
-- Name: idx_factory_planning_session_work_orders_work_order; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_planning_session_work_orders_work_order ON public.factory_planning_session_work_orders USING btree (work_order_id);


--
-- Name: idx_factory_planning_sessions_analysis_work_order; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_planning_sessions_analysis_work_order ON public.factory_planning_sessions USING btree (organization_id, factory_id, draft_work_order_id) WHERE ((kind = 'work_order_analysis'::text) AND (draft_work_order_id IS NOT NULL));


--
-- Name: idx_factory_planning_sessions_canvas_run; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_planning_sessions_canvas_run ON public.factory_planning_sessions USING btree (canvas_run_id) WHERE (canvas_run_id IS NOT NULL);


--
-- Name: idx_factory_planning_sessions_factory; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_planning_sessions_factory ON public.factory_planning_sessions USING btree (factory_id);


--
-- Name: idx_factory_planning_sessions_factory_open; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_planning_sessions_factory_open ON public.factory_planning_sessions USING btree (organization_id, factory_id) WHERE (state <> 'ended'::text);


--
-- Name: idx_factory_planning_sessions_open_heartbeat; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_planning_sessions_open_heartbeat ON public.factory_planning_sessions USING btree (heartbeat_at) WHERE (state <> 'ended'::text);


--
-- Name: idx_factory_pr_feedback_handlers_canvas_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_pr_feedback_handlers_canvas_id ON public.factory_pr_feedback_handlers USING btree (canvas_id);


--
-- Name: idx_factory_pr_feedback_handlers_factory_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_pr_feedback_handlers_factory_id ON public.factory_pr_feedback_handlers USING btree (factory_id);


--
-- Name: idx_factory_pull_request_revisions_id_pull_request; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_pull_request_revisions_id_pull_request ON public.factory_pull_request_revisions USING btree (id, pull_request_id);


--
-- Name: idx_factory_pull_request_revisions_observed; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_pull_request_revisions_observed ON public.factory_pull_request_revisions USING btree (pull_request_id, observed_at DESC);


--
-- Name: idx_factory_pull_request_revisions_pull_request_sha; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_pull_request_revisions_pull_request_sha ON public.factory_pull_request_revisions USING btree (pull_request_id, sha);


--
-- Name: idx_factory_pull_request_runs_active_handler_revision; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_pull_request_runs_active_handler_revision ON public.factory_pull_request_runs USING btree (pull_request_id, revision_id, feedback_handler_id) WHERE ((revision_id IS NOT NULL) AND (feedback_handler_id IS NOT NULL) AND ((state)::text = 'active'::text));


--
-- Name: idx_factory_pull_request_runs_attempt_history; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_pull_request_runs_attempt_history ON public.factory_pull_request_runs USING btree (feedback_handler_id, pull_request_id, access_granted_at DESC);


--
-- Name: idx_factory_pull_request_runs_exclusive_queue; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_pull_request_runs_exclusive_queue ON public.factory_pull_request_runs USING btree (pull_request_id, access, access_requested_at);


--
-- Name: idx_factory_pull_requests_factory_closed_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_pull_requests_factory_closed_at ON public.factory_pull_requests USING btree (factory_id, closed_at DESC) WHERE (closed_at IS NOT NULL);


--
-- Name: idx_factory_pull_requests_factory_merged_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_pull_requests_factory_merged_at ON public.factory_pull_requests USING btree (factory_id, merged_at DESC) WHERE (merged_at IS NOT NULL);


--
-- Name: idx_factory_pull_requests_factory_provider_external; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_pull_requests_factory_provider_external ON public.factory_pull_requests USING btree (factory_id, provider, external_id) WHERE (external_id IS NOT NULL);


--
-- Name: idx_factory_pull_requests_factory_provider_repo_number; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_pull_requests_factory_provider_repo_number ON public.factory_pull_requests USING btree (factory_id, provider, repository, number);


--
-- Name: idx_factory_pull_requests_factory_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_pull_requests_factory_state ON public.factory_pull_requests USING btree (factory_id, state);


--
-- Name: idx_factory_pull_requests_factory_url; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_pull_requests_factory_url ON public.factory_pull_requests USING btree (factory_id, url);


--
-- Name: idx_factory_pull_requests_work_order; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_pull_requests_work_order ON public.factory_pull_requests USING btree (work_order_id, created_at);


--
-- Name: idx_factory_velocity_merges_factory_provider_repo_num; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_velocity_merges_factory_provider_repo_num ON public.factory_velocity_repository_merges USING btree (factory_id, provider, repository, number);


--
-- Name: idx_factory_velocity_repository_merges_factory_merged_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_velocity_repository_merges_factory_merged_at ON public.factory_velocity_repository_merges USING btree (factory_id, merged_at DESC);


--
-- Name: idx_factory_velocity_syncs_synced_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_velocity_syncs_synced_at ON public.factory_velocity_syncs USING btree (synced_at NULLS FIRST);


--
-- Name: idx_factory_work_order_artifacts_factory_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_artifacts_factory_created ON public.factory_work_order_artifacts USING btree (factory_id, created_at DESC);


--
-- Name: idx_factory_work_order_artifacts_factory_key_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_work_order_artifacts_factory_key_unique ON public.factory_work_order_artifacts USING btree (factory_id, key) WHERE (key IS NOT NULL);


--
-- Name: idx_factory_work_order_artifacts_work_order_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_artifacts_work_order_created ON public.factory_work_order_artifacts USING btree (work_order_id, created_at DESC);


--
-- Name: idx_factory_work_order_assignees_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_assignees_user_id ON public.factory_work_order_assignees USING btree (user_id);


--
-- Name: idx_factory_work_order_assignees_work_order_created_user; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_assignees_work_order_created_user ON public.factory_work_order_assignees USING btree (work_order_id, created_at, user_id);


--
-- Name: idx_factory_work_order_attached_runs_run; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_attached_runs_run ON public.factory_work_order_attached_runs USING btree (run_id);


--
-- Name: idx_factory_work_order_checks_factory_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_checks_factory_created ON public.factory_work_order_checks USING btree (factory_id, created_at DESC);


--
-- Name: idx_factory_work_order_checks_order_repository_key_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_factory_work_order_checks_order_repository_key_unique ON public.factory_work_order_checks USING btree (work_order_id, repository, key);


--
-- Name: idx_factory_work_order_comment_mentions_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_comment_mentions_user_id ON public.factory_work_order_comment_mentions USING btree (user_id);


--
-- Name: idx_factory_work_order_comments_factory; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_comments_factory ON public.factory_work_order_comments USING btree (factory_id);


--
-- Name: idx_factory_work_order_comments_work_order_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_comments_work_order_created ON public.factory_work_order_comments USING btree (work_order_id, created_at, id);


--
-- Name: idx_factory_work_order_events_status_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_events_status_created_at ON public.factory_work_order_events USING btree (created_at) WHERE (type = 'order.status.updated'::text);


--
-- Name: idx_factory_work_order_events_work_order_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_events_work_order_created ON public.factory_work_order_events USING btree (work_order_id, created_at DESC);


--
-- Name: idx_factory_work_order_executions_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_executions_created_at ON public.factory_work_order_executions USING btree (created_at);


--
-- Name: idx_factory_work_order_executions_factory_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_executions_factory_id ON public.factory_work_order_executions USING btree (factory_id);


--
-- Name: idx_factory_work_order_executions_line_dispatch; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_executions_line_dispatch ON public.factory_work_order_executions USING btree (line_dispatch_id);


--
-- Name: idx_factory_work_order_executions_work_order_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_executions_work_order_created ON public.factory_work_order_executions USING btree (work_order_id, created_at DESC);


--
-- Name: idx_factory_work_order_executions_work_order_line_active; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_executions_work_order_line_active ON public.factory_work_order_executions USING btree (work_order_id, line_id) WHERE ((status)::text = ANY ((ARRAY['pending'::character varying, 'running'::character varying])::text[]));


--
-- Name: idx_factory_work_order_line_dispatches_active; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_line_dispatches_active ON public.factory_work_order_line_dispatches USING btree (work_order_id) WHERE ((state)::text = 'active'::text);


--
-- Name: idx_factory_work_order_line_dispatches_factory_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_line_dispatches_factory_id ON public.factory_work_order_line_dispatches USING btree (factory_id);


--
-- Name: idx_factory_work_order_line_dispatches_work_order; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_line_dispatches_work_order ON public.factory_work_order_line_dispatches USING btree (work_order_id);


--
-- Name: idx_factory_work_order_queue_items_factory; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_queue_items_factory ON public.factory_work_order_queue_items USING btree (factory_id);


--
-- Name: idx_factory_work_order_queue_items_order; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_queue_items_order ON public.factory_work_order_queue_items USING btree (work_order_id);


--
-- Name: idx_factory_work_order_queue_items_stage; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_queue_items_stage ON public.factory_work_order_queue_items USING btree (line_id, app_id, stage_key, created_at);


--
-- Name: idx_factory_work_order_refinement_runs_work_order; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_order_refinement_runs_work_order ON public.factory_work_order_refinement_runs USING btree (work_order_id);


--
-- Name: idx_factory_work_orders_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_orders_created_at ON public.factory_work_orders USING btree (created_at);


--
-- Name: idx_factory_work_orders_factory_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_orders_factory_state ON public.factory_work_orders USING btree (factory_id, state);


--
-- Name: idx_factory_work_orders_organization_state_result; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_orders_organization_state_result ON public.factory_work_orders USING btree (organization_id, state, result);


--
-- Name: idx_factory_work_orders_origin_url; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_orders_origin_url ON public.factory_work_orders USING hash (origin_url) WHERE (origin_url IS NOT NULL);


--
-- Name: idx_factory_work_orders_source_run_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_factory_work_orders_source_run_id ON public.factory_work_orders USING btree (source_run_id) WHERE (source_run_id IS NOT NULL);


--
-- Name: idx_files_factory_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_files_factory_id ON public.files USING btree (factory_id);


--
-- Name: idx_files_organization_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_files_organization_id ON public.files USING btree (organization_id);


--
-- Name: idx_files_stale_pending; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_files_stale_pending ON public.files USING btree (updated_at) WHERE ((state)::text = ANY ((ARRAY['pending'::character varying, 'failed'::character varying])::text[]));


--
-- Name: idx_files_work_order_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_files_work_order_id ON public.files USING btree (work_order_id);


--
-- Name: idx_group_metadata_lookup; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_group_metadata_lookup ON public.group_metadata USING btree (group_name, domain_type, domain_id);


--
-- Name: idx_hosted_model_call_outcomes_occurred_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_hosted_model_call_outcomes_occurred_at ON public.hosted_model_call_outcomes USING btree (occurred_at);


--
-- Name: idx_linear_webhook_receipts_processed_delivery; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_linear_webhook_receipts_processed_delivery ON public.linear_webhook_receipts USING btree (webhook_id, delivery_key) WHERE ((delivery_key <> ''::text) AND (outcome = ANY (ARRAY['accepted'::text, 'ignored'::text])));


--
-- Name: idx_linear_webhook_receipts_received_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_linear_webhook_receipts_received_at ON public.linear_webhook_receipts USING btree (received_at DESC);


--
-- Name: idx_node_requests_state_run_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_node_requests_state_run_at ON public.workflow_node_requests USING btree (state, run_at) WHERE ((state)::text = 'pending'::text);


--
-- Name: idx_org_llm_credit_grants_org; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_org_llm_credit_grants_org ON public.organization_llm_credit_grants USING btree (organization_id, created_at DESC);


--
-- Name: idx_org_llm_credit_grants_polar_order; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_org_llm_credit_grants_polar_order ON public.organization_llm_credit_grants USING btree (polar_order_id) WHERE ((polar_order_id IS NOT NULL) AND (kind = ANY (ARRAY['topup'::text, 'included'::text])));


--
-- Name: idx_org_llm_credit_grants_polar_refund; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_org_llm_credit_grants_polar_refund ON public.organization_llm_credit_grants USING btree (polar_refund_id) WHERE (polar_refund_id IS NOT NULL);


--
-- Name: idx_org_llm_credit_grants_welcome; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_org_llm_credit_grants_welcome ON public.organization_llm_credit_grants USING btree (organization_id) WHERE (kind = 'welcome'::text);


--
-- Name: idx_organization_billing_checkouts_organization_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_organization_billing_checkouts_organization_created ON public.organization_billing_checkouts USING btree (organization_id, created_at);


--
-- Name: idx_organization_seat_purchases_organization_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_organization_seat_purchases_organization_created ON public.organization_seat_purchases USING btree (organization_id, created_at);


--
-- Name: idx_organizations_deleted_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_organizations_deleted_at ON public.organizations USING btree (deleted_at);


--
-- Name: idx_role_metadata_lookup; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_role_metadata_lookup ON public.role_metadata USING btree (role_name, domain_type, domain_id);


--
-- Name: idx_sentry_app_install_grants_expires_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sentry_app_install_grants_expires_at ON public.sentry_app_install_grants USING btree (expires_at);


--
-- Name: idx_sentry_webhook_receipts_received_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sentry_webhook_receipts_received_at ON public.sentry_webhook_receipts USING btree (received_at DESC);


--
-- Name: idx_task_chat_messages_action_run_v3; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_chat_messages_action_run_v3 ON public.task_chat_messages USING btree ((
CASE
    WHEN ((data ->> 'run_id'::text) ~ '^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$'::text) THEN ((data ->> 'run_id'::text))::uuid
    ELSE NULL::uuid
END)) WHERE ((kind = 'action'::text) AND ((data ->> 'state'::text) = ANY (ARRAY['running'::text, 'queued'::text])));


--
-- Name: idx_user_api_tokens_token_hash; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_user_api_tokens_token_hash ON public.user_api_tokens USING btree (token_hash);


--
-- Name: idx_user_api_tokens_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_user_api_tokens_user_id ON public.user_api_tokens USING btree (user_id);


--
-- Name: idx_user_canvas_preferences_user_starred; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_user_canvas_preferences_user_starred ON public.user_canvas_preferences USING btree (organization_id, user_id, starred_at DESC) WHERE (starred_at IS NOT NULL);


--
-- Name: idx_webhooks_app_installation_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_webhooks_app_installation_id ON public.webhooks USING btree (app_installation_id);


--
-- Name: idx_webhooks_deleted_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_webhooks_deleted_at ON public.webhooks USING btree (deleted_at);


--
-- Name: idx_webhooks_factory_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_webhooks_factory_id ON public.webhooks USING btree (factory_id);


--
-- Name: idx_webhooks_factory_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_webhooks_factory_name ON public.webhooks USING btree (factory_id, name) WHERE ((factory_id IS NOT NULL) AND (deleted_at IS NULL));


--
-- Name: idx_workflow_events_dedup_key; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_events_dedup_key ON public.workflow_events USING btree (workflow_id, node_id, dedup_key) WHERE (dedup_key IS NOT NULL);


--
-- Name: idx_workflow_events_execution_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_events_execution_id ON public.workflow_events USING btree (execution_id);


--
-- Name: idx_workflow_events_legacy_vcs_pull_request; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_events_legacy_vcs_pull_request ON public.workflow_events USING btree (workflow_id, node_id) WHERE ((dedup_key IS NULL) AND ((data ->> 'type'::text) = ANY (ARRAY['github.pullRequest'::text, 'bitbucket.pullRequest'::text])));


--
-- Name: idx_workflow_events_run_id_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_events_run_id_state ON public.workflow_events USING btree (run_id, state);


--
-- Name: idx_workflow_events_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_events_state ON public.workflow_events USING btree (state);


--
-- Name: idx_workflow_events_workflow_node_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_events_workflow_node_id ON public.workflow_events USING btree (workflow_id, node_id);


--
-- Name: idx_workflow_node_execution_kvs_ekv; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_node_execution_kvs_ekv ON public.workflow_node_execution_kvs USING btree (execution_id, key, value);


--
-- Name: idx_workflow_node_execution_kvs_workflow_node_key_value; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_node_execution_kvs_workflow_node_key_value ON public.workflow_node_execution_kvs USING btree (workflow_id, node_id, key, value);


--
-- Name: idx_workflow_node_executions_active_queue; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_node_executions_active_queue ON public.workflow_node_executions USING btree (workflow_id, node_id, queue_name) WHERE ((state)::text = ANY ((ARRAY['pending'::character varying, 'started'::character varying, 'cancelling'::character varying])::text[]));


--
-- Name: idx_workflow_node_executions_event_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_node_executions_event_id ON public.workflow_node_executions USING btree (event_id);


--
-- Name: idx_workflow_node_executions_previous_execution_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_node_executions_previous_execution_id ON public.workflow_node_executions USING btree (previous_execution_id);


--
-- Name: idx_workflow_node_executions_root_event_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_node_executions_root_event_id ON public.workflow_node_executions USING btree (root_event_id);


--
-- Name: idx_workflow_node_executions_run_id_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_node_executions_run_id_state ON public.workflow_node_executions USING btree (run_id, state);


--
-- Name: idx_workflow_node_executions_state_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_node_executions_state_created_at ON public.workflow_node_executions USING btree (state, created_at DESC);


--
-- Name: idx_workflow_node_executions_workflow_node_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_node_executions_workflow_node_id ON public.workflow_node_executions USING btree (workflow_id, node_id);


--
-- Name: idx_workflow_node_installation_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_node_installation_id ON public.workflow_nodes USING btree (app_installation_id);


--
-- Name: idx_workflow_node_queue_items_root_event_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_node_queue_items_root_event_id ON public.workflow_node_queue_items USING btree (root_event_id);


--
-- Name: idx_workflow_node_queue_items_run_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_node_queue_items_run_id ON public.workflow_node_queue_items USING btree (run_id);


--
-- Name: idx_workflow_node_requests_completed_updated_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_node_requests_completed_updated_at ON public.workflow_node_requests USING btree (updated_at) WHERE ((state)::text = 'completed'::text);


--
-- Name: idx_workflow_node_requests_execution_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_node_requests_execution_id ON public.workflow_node_requests USING btree (execution_id);


--
-- Name: idx_workflow_nodes_deleted_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_nodes_deleted_at ON public.workflow_nodes USING btree (deleted_at);


--
-- Name: idx_workflow_nodes_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_nodes_state ON public.workflow_nodes USING btree (state);


--
-- Name: idx_workflow_runs_cancelling; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_runs_cancelling ON public.workflow_runs USING btree (cancelled_at) WHERE ((state)::text = 'cancelling'::text);


--
-- Name: idx_workflow_runs_parent_execution; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_runs_parent_execution ON public.workflow_runs USING btree (parent_workflow_id, parent_execution_id) WHERE (parent_execution_id IS NOT NULL);


--
-- Name: idx_workflow_runs_parent_run_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_runs_parent_run_id ON public.workflow_runs USING btree (parent_run_id) INCLUDE (id) WHERE (parent_run_id IS NOT NULL);


--
-- Name: idx_workflow_runs_retention_finished_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_runs_retention_finished_at ON public.workflow_runs USING btree (finished_at) WHERE (((state)::text = 'finished'::text) AND (finished_at IS NOT NULL));


--
-- Name: idx_workflow_runs_version_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_runs_version_id ON public.workflow_runs USING btree (version_id);


--
-- Name: idx_workflow_runs_workflow_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_runs_workflow_created_at ON public.workflow_runs USING btree (workflow_id, created_at DESC);


--
-- Name: idx_workflow_runs_workflow_node_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_runs_workflow_node_id ON public.workflow_runs USING btree (workflow_id, node_id);


--
-- Name: idx_workflow_runs_workflow_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_runs_workflow_state ON public.workflow_runs USING btree (workflow_id, state);


--
-- Name: idx_workflow_staged_files_workflow_user; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_staged_files_workflow_user ON public.workflow_staged_files USING btree (workflow_id, user_id);


--
-- Name: idx_workflow_versions_commit_sha; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_versions_commit_sha ON public.workflow_versions USING btree (workflow_id, commit_sha) WHERE ((commit_sha)::text <> ''::text);


--
-- Name: idx_workflow_versions_owner; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_versions_owner ON public.workflow_versions USING btree (owner_id);


--
-- Name: idx_workflow_versions_workflow_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflow_versions_workflow_id ON public.workflow_versions USING btree (workflow_id);


--
-- Name: idx_workflows_deleted_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflows_deleted_at ON public.workflows USING btree (deleted_at);


--
-- Name: idx_workflows_factory_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflows_factory_id ON public.workflows USING btree (factory_id) WHERE (factory_id IS NOT NULL);


--
-- Name: idx_workflows_live_version_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflows_live_version_id ON public.workflows USING btree (live_version_id);


--
-- Name: idx_workflows_organization_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workflows_organization_id ON public.workflows USING btree (organization_id);


--
-- Name: idx_workspace_usage_events_compute_factory_occurred; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workspace_usage_events_compute_factory_occurred ON public.workspace_usage_events USING btree (factory_id, occurred_at DESC) WHERE ((usage_kind = 'compute'::text) AND (factory_id IS NOT NULL));


--
-- Name: idx_workspace_usage_events_compute_machine; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workspace_usage_events_compute_machine ON public.workspace_usage_events USING btree (organization_id, machine_type, occurred_at DESC) WHERE (usage_kind = 'compute'::text);


--
-- Name: idx_workspace_usage_events_compute_org_occurred; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workspace_usage_events_compute_org_occurred ON public.workspace_usage_events USING btree (organization_id, occurred_at DESC) WHERE (usage_kind = 'compute'::text);


--
-- Name: idx_workspace_usage_events_execution; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workspace_usage_events_execution ON public.workspace_usage_events USING btree (work_order_execution_id) WHERE (work_order_execution_id IS NOT NULL);


--
-- Name: idx_workspace_usage_events_factory_occurred; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workspace_usage_events_factory_occurred ON public.workspace_usage_events USING btree (factory_id, occurred_at DESC) WHERE (factory_id IS NOT NULL);


--
-- Name: idx_workspace_usage_events_org_occurred; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workspace_usage_events_org_occurred ON public.workspace_usage_events USING btree (organization_id, occurred_at DESC);


--
-- Name: idx_workspace_usage_events_work_order; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workspace_usage_events_work_order ON public.workspace_usage_events USING btree (work_order_id) WHERE (work_order_id IS NOT NULL);


--
-- Name: index_accounts_on_deleted_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_accounts_on_deleted_at ON public.accounts USING btree (deleted_at);


--
-- Name: index_built_in_automation_resets_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_built_in_automation_resets_on_account_id ON public.built_in_automation_resets USING btree (account_id);


--
-- Name: index_mcp_oauth_clients_on_client_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_mcp_oauth_clients_on_client_id ON public.mcp_oauth_clients USING btree (client_id);


--
-- Name: index_mcp_oauth_clients_on_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_mcp_oauth_clients_on_created_at ON public.mcp_oauth_clients USING btree (created_at);


--
-- Name: index_mcp_oauth_clients_on_provisional_expiry; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_mcp_oauth_clients_on_provisional_expiry ON public.mcp_oauth_clients USING btree (provisional_expires_at, id) WHERE (provisional_expires_at IS NOT NULL);


--
-- Name: index_mcp_oauth_codes_on_code_hash; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_mcp_oauth_codes_on_code_hash ON public.mcp_oauth_codes USING btree (code_hash);


--
-- Name: index_mcp_oauth_refresh_tokens_on_token_hash; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_mcp_oauth_refresh_tokens_on_token_hash ON public.mcp_oauth_refresh_tokens USING btree (token_hash);


--
-- Name: index_organizations_on_created_by_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_organizations_on_created_by_account_id ON public.organizations USING btree (created_by_account_id);


--
-- Name: installation_admin_organization_pins_account_pinned_at_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX installation_admin_organization_pins_account_pinned_at_idx ON public.installation_admin_organization_pins USING btree (account_id, pinned_at DESC);


--
-- Name: installation_license_activations_activated_at_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX installation_license_activations_activated_at_idx ON public.installation_license_activations USING btree (activated_at DESC);


--
-- Name: installation_license_activations_license_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX installation_license_activations_license_id_idx ON public.installation_license_activations USING btree (license_id);


--
-- Name: installation_license_activations_one_open; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX installation_license_activations_one_open ON public.installation_license_activations USING btree ((true)) WHERE (deactivated_at IS NULL);


--
-- Name: organization_billing_plans_catalog; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX organization_billing_plans_catalog ON public.organization_billing_plans USING btree (plan_id);


--
-- Name: organization_domains_org_domain; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX organization_domains_org_domain ON public.organization_domains USING btree (organization_id, domain);


--
-- Name: organization_domains_verified_domain; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX organization_domains_verified_domain ON public.organization_domains USING btree (domain) WHERE (verified_at IS NOT NULL);


--
-- Name: organization_enterprise_features_feature_key_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX organization_enterprise_features_feature_key_idx ON public.organization_enterprise_features USING btree (feature_key);


--
-- Name: organization_invitation_replaced_tokens_invitation_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX organization_invitation_replaced_tokens_invitation_id_idx ON public.organization_invitation_replaced_tokens USING btree (invitation_id);


--
-- Name: organization_invitation_sends_email_sent_at_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX organization_invitation_sends_email_sent_at_idx ON public.organization_invitation_sends USING btree (email, sent_at);


--
-- Name: organization_invitation_sends_organization_id_email_sent_at_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX organization_invitation_sends_organization_id_email_sent_at_idx ON public.organization_invitation_sends USING btree (organization_id, email, sent_at);


--
-- Name: organization_invitation_sends_organization_id_sent_at_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX organization_invitation_sends_organization_id_sent_at_idx ON public.organization_invitation_sends USING btree (organization_id, sent_at);


--
-- Name: organization_invitations_pending_email_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX organization_invitations_pending_email_idx ON public.organization_invitations USING btree (organization_id, lower((email)::text)) WHERE ((state)::text = 'pending'::text);


--
-- Name: organization_suspension_events_history_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX organization_suspension_events_history_idx ON public.organization_suspension_events USING btree (organization_id, created_at DESC, id DESC);


--
-- Name: organization_suspension_events_pending_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX organization_suspension_events_pending_idx ON public.organization_suspension_events USING btree (created_at) WHERE ((action = 'suspend'::text) AND (cancellation_completed_at IS NULL));


--
-- Name: organizations_slug_active_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX organizations_slug_active_key ON public.organizations USING btree (slug) WHERE (deleted_at IS NULL);


--
-- Name: password_login_attempts_expires_at_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX password_login_attempts_expires_at_idx ON public.password_login_attempts USING btree (expires_at);


--
-- Name: runner_fleets_scope_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX runner_fleets_scope_idx ON public.runner_fleets USING btree (scope_type, scope_id) WHERE (deleted_at IS NULL);


--
-- Name: runner_fleets_scope_slug_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX runner_fleets_scope_slug_key ON public.runner_fleets USING btree (scope_type, COALESCE(scope_id, '00000000-0000-0000-0000-000000000000'::uuid), slug) WHERE (deleted_at IS NULL);


--
-- Name: runner_registrations_active_runner_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX runner_registrations_active_runner_key ON public.runner_registrations USING btree (runner_id) WHERE ((consumed_at IS NULL) AND (revoked_at IS NULL));


--
-- Name: runner_registrations_expiry_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX runner_registrations_expiry_idx ON public.runner_registrations USING btree (expires_at) WHERE ((consumed_at IS NULL) AND (revoked_at IS NULL));


--
-- Name: runner_task_log_lifecycles_archiving_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX runner_task_log_lifecycles_archiving_idx ON public.runner_task_log_lifecycles USING btree (state, updated_at) WHERE ((state)::text = ANY ((ARRAY['archivable'::character varying, 'archiving'::character varying, 'archived'::character varying])::text[]));


--
-- Name: runner_tasks_fleet_state_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX runner_tasks_fleet_state_idx ON public.runner_tasks USING btree (fleet_id, state, queued_at);


--
-- Name: runner_tasks_integrated_finish_time; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX runner_tasks_integrated_finish_time ON public.runner_tasks USING btree (finished_at) WHERE (((backend)::text = 'integrated'::text) AND (started_at IS NOT NULL));


--
-- Name: runner_tasks_organization_active_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX runner_tasks_organization_active_idx ON public.runner_tasks USING btree (organization_id) WHERE (((backend)::text = 'integrated'::text) AND ((state)::text = ANY ((ARRAY['queued'::character varying, 'reserved'::character varying, 'running'::character varying])::text[])));


--
-- Name: runner_tasks_organization_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX runner_tasks_organization_idx ON public.runner_tasks USING btree (organization_id, created_at);


--
-- Name: runner_tasks_organization_pending_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX runner_tasks_organization_pending_idx ON public.runner_tasks USING btree (organization_id, queued_at, id) WHERE (((backend)::text = 'integrated'::text) AND ((state)::text = 'pending'::text));


--
-- Name: runner_tasks_runner_id_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX runner_tasks_runner_id_key ON public.runner_tasks USING btree (runner_id) WHERE ((runner_id IS NOT NULL) AND ((state)::text = ANY ((ARRAY['reserved'::character varying, 'running'::character varying])::text[])));


--
-- Name: runners_fleet_creation_idempotency_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX runners_fleet_creation_idempotency_key ON public.runners USING btree (fleet_id, creation_idempotency_key) WHERE (creation_idempotency_key IS NOT NULL);


--
-- Name: runners_fleet_state_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX runners_fleet_state_idx ON public.runners USING btree (fleet_id, state);


--
-- Name: runners_last_seen_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX runners_last_seen_idx ON public.runners USING btree (last_seen_at) WHERE ((state)::text = ANY ((ARRAY['idle'::character varying, 'busy'::character varying])::text[]));


--
-- Name: scim_tokens_connection_active; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX scim_tokens_connection_active ON public.scim_tokens USING btree (connection_id) WHERE (revoked_at IS NULL);


--
-- Name: sso_connections_one_per_org; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX sso_connections_one_per_org ON public.sso_connections USING btree (organization_id);


--
-- Name: sso_identities_account; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX sso_identities_account ON public.sso_identities USING btree (connection_id, account_id);


--
-- Name: sso_identities_connection_email; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sso_identities_connection_email ON public.sso_identities USING btree (connection_id, lower(email));


--
-- Name: sso_identities_connection_user_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX sso_identities_connection_user_name ON public.sso_identities USING btree (connection_id, lower(scim_user_name)) WHERE ((scim_user_name IS NOT NULL) AND (scim_user_name <> ''::text));


--
-- Name: sso_identities_external_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX sso_identities_external_id ON public.sso_identities USING btree (connection_id, external_id) WHERE (external_id IS NOT NULL);


--
-- Name: sso_identities_idp_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sso_identities_idp_session ON public.sso_identities USING btree (connection_id, idp_session_id) WHERE (idp_session_id IS NOT NULL);


--
-- Name: sso_identities_idp_subject; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sso_identities_idp_subject ON public.sso_identities USING btree (connection_id, idp_subject) WHERE (idp_subject IS NOT NULL);


--
-- Name: sso_identities_subject; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX sso_identities_subject ON public.sso_identities USING btree (connection_id, subject) WHERE (subject IS NOT NULL);


--
-- Name: sso_identity_sessions_active_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sso_identity_sessions_active_session ON public.sso_identity_sessions USING btree (connection_id, idp_session_id, created_at DESC) WHERE (revoked_at IS NULL);


--
-- Name: sso_identity_sessions_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sso_identity_sessions_created_at ON public.sso_identity_sessions USING btree (created_at);


--
-- Name: sso_identity_sessions_identity; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sso_identity_sessions_identity ON public.sso_identity_sessions USING btree (identity_id) WHERE (revoked_at IS NULL);


--
-- Name: sso_identity_sessions_revoked; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sso_identity_sessions_revoked ON public.sso_identity_sessions USING btree (revoked_at) WHERE (revoked_at IS NOT NULL);


--
-- Name: sso_logout_replays_expires_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sso_logout_replays_expires_at ON public.sso_logout_replays USING btree (expires_at);


--
-- Name: task_chat_attachments_message_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX task_chat_attachments_message_id_idx ON public.task_chat_attachments USING btree (message_id);


--
-- Name: task_chat_messages_action_run_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX task_chat_messages_action_run_idx ON public.task_chat_messages USING btree (((data ->> 'run_id'::text))) WHERE (kind = 'action'::text);


--
-- Name: task_chat_messages_author_run_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX task_chat_messages_author_run_id_idx ON public.task_chat_messages USING btree (author_run_id) WHERE (author_run_id IS NOT NULL);


--
-- Name: task_chat_messages_chat_created_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX task_chat_messages_chat_created_idx ON public.task_chat_messages USING btree (chat_id, created_at, id);


--
-- Name: task_chat_messages_chat_sequence_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX task_chat_messages_chat_sequence_key ON public.task_chat_messages USING btree (chat_id, sequence);


--
-- Name: task_chat_messages_source_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX task_chat_messages_source_key ON public.task_chat_messages USING btree (chat_id, source_message_id) WHERE ((source_message_id IS NOT NULL) AND ((data ->> 'source'::text) = 'planning_session'::text));


--
-- Name: task_chat_run_requests_chat_request_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX task_chat_run_requests_chat_request_key ON public.task_chat_run_requests USING btree (chat_id, request_id);


--
-- Name: task_chat_run_requests_run_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX task_chat_run_requests_run_id_idx ON public.task_chat_run_requests USING btree (run_id) WHERE (run_id IS NOT NULL);


--
-- Name: task_chats_canvas_run_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX task_chats_canvas_run_id_idx ON public.task_chats USING btree (canvas_run_id) WHERE (canvas_run_id IS NOT NULL);


--
-- Name: task_chats_factory_id_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX task_chats_factory_id_idx ON public.task_chats USING btree (factory_id);


--
-- Name: task_chats_work_order_id_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX task_chats_work_order_id_key ON public.task_chats USING btree (work_order_id);


--
-- Name: unique_api_key_in_organization; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX unique_api_key_in_organization ON public.users USING btree (organization_id, name) WHERE ((type)::text = 'api_key'::text);


--
-- Name: unique_human_user_in_organization; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX unique_human_user_in_organization ON public.users USING btree (organization_id, account_id, email) WHERE ((type)::text = 'human'::text);


--
-- Name: uq_organization_billing_checkouts_polar_checkout; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uq_organization_billing_checkouts_polar_checkout ON public.organization_billing_checkouts USING btree (polar_checkout_id) WHERE (polar_checkout_id IS NOT NULL);


--
-- Name: uq_organization_billing_checkouts_unresolved; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uq_organization_billing_checkouts_unresolved ON public.organization_billing_checkouts USING btree (organization_id) WHERE (state = ANY (ARRAY['creating'::text, 'ambiguous'::text, 'open'::text]));


--
-- Name: uq_organization_seat_purchases_in_flight; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uq_organization_seat_purchases_in_flight ON public.organization_seat_purchases USING btree (organization_id) WHERE (status = ANY (ARRAY['pending'::text, 'unknown'::text]));


--
-- Name: uq_organization_seat_purchases_operation_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX uq_organization_seat_purchases_operation_key ON public.organization_seat_purchases USING btree (organization_id, operation_key) WHERE (operation_key IS NOT NULL);


--
-- Name: usage_price_books_one_current; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX usage_price_books_one_current ON public.usage_price_books USING btree ((true)) WHERE is_current;


--
-- Name: vcs_provider_bindings_organization_installation_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX vcs_provider_bindings_organization_installation_idx ON public.vcs_provider_integration_bindings USING btree (organization_id, provider, installation_id);


--
-- Name: vcs_provider_install_requests_requester_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX vcs_provider_install_requests_requester_idx ON public.vcs_provider_install_requests USING btree (provider, requester_id);


--
-- Name: vcs_provider_installation_reconcile_jobs_due_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX vcs_provider_installation_reconcile_jobs_due_idx ON public.vcs_provider_installation_reconcile_jobs USING btree (provider, run_at) WHERE (locked_at IS NULL);


--
-- Name: vcs_provider_installation_reconcile_requesters_organization_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX vcs_provider_installation_reconcile_requesters_organization_idx ON public.vcs_provider_installation_reconcile_requesters USING btree (provider, organization_id);


--
-- Name: vcs_provider_installations_account_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX vcs_provider_installations_account_idx ON public.vcs_provider_installations USING btree (provider, account_id) WHERE (account_id IS NOT NULL);


--
-- Name: vcs_provider_integration_bindings_installation_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX vcs_provider_integration_bindings_installation_idx ON public.vcs_provider_integration_bindings USING btree (provider, installation_id);


--
-- Name: vcs_provider_integration_repositories_repository_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX vcs_provider_integration_repositories_repository_idx ON public.vcs_provider_integration_repositories USING btree (provider, repository_id);


--
-- Name: vcs_provider_repositories_collaborators_synced_at_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX vcs_provider_repositories_collaborators_synced_at_idx ON public.vcs_provider_repositories USING btree (provider, collaborators_synced_at);


--
-- Name: vcs_provider_repositories_full_name_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX vcs_provider_repositories_full_name_idx ON public.vcs_provider_repositories USING btree (provider, lower(full_name));


--
-- Name: vcs_provider_repositories_installation_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX vcs_provider_repositories_installation_idx ON public.vcs_provider_repositories USING btree (provider, installation_id);


--
-- Name: vcs_provider_repository_collaborators_user_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX vcs_provider_repository_collaborators_user_idx ON public.vcs_provider_repository_collaborators USING btree (provider, provider_user_id);


--
-- Name: vcs_provider_repository_sync_jobs_due_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX vcs_provider_repository_sync_jobs_due_idx ON public.vcs_provider_repository_sync_jobs USING btree (provider, priority DESC, run_at) WHERE (locked_at IS NULL);


--
-- Name: workflow_runs_factory_active_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX workflow_runs_factory_active_idx ON public.workflow_runs USING btree (((factory_context ->> 'factoryId'::text)), ((factory_context ->> 'stageKey'::text)), created_at, id) WHERE ((factory_context IS NOT NULL) AND ((state)::text = ANY ((ARRAY['pending'::character varying, 'started'::character varying, 'cancelling'::character varying])::text[])));


--
-- Name: workflow_runs_factory_stage_history_idx; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX workflow_runs_factory_stage_history_idx ON public.workflow_runs USING btree (((factory_context ->> 'factoryId'::text)), ((factory_context ->> 'stageKey'::text)), created_at DESC, id DESC) WHERE (factory_context IS NOT NULL);


--
-- Name: workflows_factory_id_name_active_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX workflows_factory_id_name_active_key ON public.workflows USING btree (factory_id, name) WHERE ((factory_id IS NOT NULL) AND (deleted_at IS NULL));


--
-- Name: workflows_organization_id_name_active_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX workflows_organization_id_name_active_key ON public.workflows USING btree (organization_id, name) WHERE ((factory_id IS NULL) AND (deleted_at IS NULL));


--
-- Name: workspace_templates_repository_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX workspace_templates_repository_index ON public.workspace_templates USING btree (repository);


--
-- Name: workspace_usage_events_hosted_model_time; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX workspace_usage_events_hosted_model_time ON public.workspace_usage_events USING btree (occurred_at) WHERE ((usage_kind = 'model'::text) AND (funding_source = 'hosted'::text));


--
-- Name: factory_planning_session_messages forward_legacy_planning_message_to_task_chat; Type: TRIGGER; Schema: public; Owner: -
--

CREATE TRIGGER forward_legacy_planning_message_to_task_chat AFTER INSERT ON public.factory_planning_session_messages FOR EACH ROW EXECUTE FUNCTION public.forward_legacy_planning_message_to_task_chat();


--
-- Name: account_abuse_events account_abuse_events_account_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_abuse_events
    ADD CONSTRAINT account_abuse_events_account_id_fkey FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: account_abuse_states account_abuse_states_account_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_abuse_states
    ADD CONSTRAINT account_abuse_states_account_id_fkey FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: account_linked_accounts account_linked_accounts_account_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_linked_accounts
    ADD CONSTRAINT account_linked_accounts_account_id_fkey FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: account_password_auth account_password_auth_account_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_password_auth
    ADD CONSTRAINT account_password_auth_account_id_fkey FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: account_providers account_providers_account_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_providers
    ADD CONSTRAINT account_providers_account_id_fkey FOREIGN KEY (account_id) REFERENCES public.accounts(id);


--
-- Name: app_installation_requests app_installation_requests_app_installation_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.app_installation_requests
    ADD CONSTRAINT app_installation_requests_app_installation_id_fkey FOREIGN KEY (app_installation_id) REFERENCES public.app_installations(id) ON DELETE CASCADE;


--
-- Name: app_installation_secrets app_installation_secrets_installation_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.app_installation_secrets
    ADD CONSTRAINT app_installation_secrets_installation_id_fkey FOREIGN KEY (installation_id) REFERENCES public.app_installations(id) ON DELETE CASCADE;


--
-- Name: app_installation_secrets app_installation_secrets_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.app_installation_secrets
    ADD CONSTRAINT app_installation_secrets_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: app_installation_subscriptions app_installation_subscriptions_installation_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.app_installation_subscriptions
    ADD CONSTRAINT app_installation_subscriptions_installation_id_fkey FOREIGN KEY (installation_id) REFERENCES public.app_installations(id) ON DELETE CASCADE;


--
-- Name: app_installation_subscriptions app_installation_subscriptions_workflow_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.app_installation_subscriptions
    ADD CONSTRAINT app_installation_subscriptions_workflow_id_fkey FOREIGN KEY (workflow_id) REFERENCES public.workflows(id) ON DELETE CASCADE;


--
-- Name: app_installation_subscriptions app_installation_subscriptions_workflow_id_node_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.app_installation_subscriptions
    ADD CONSTRAINT app_installation_subscriptions_workflow_id_node_id_fkey FOREIGN KEY (workflow_id, node_id) REFERENCES public.workflow_nodes(workflow_id, node_id) ON DELETE CASCADE;


--
-- Name: app_installations app_installations_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.app_installations
    ADD CONSTRAINT app_installations_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: app_messages app_messages_canvas_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.app_messages
    ADD CONSTRAINT app_messages_canvas_id_fkey FOREIGN KEY (canvas_id) REFERENCES public.workflows(id) ON DELETE CASCADE;


--
-- Name: app_messages app_messages_canvas_id_node_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.app_messages
    ADD CONSTRAINT app_messages_canvas_id_node_id_fkey FOREIGN KEY (canvas_id, node_id) REFERENCES public.workflow_nodes(workflow_id, node_id) ON DELETE CASCADE;


--
-- Name: application_encryption_migrations application_encryption_migrations_target_key_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.application_encryption_migrations
    ADD CONSTRAINT application_encryption_migrations_target_key_id_fkey FOREIGN KEY (target_key_id) REFERENCES public.application_encryption_keys(id);


--
-- Name: automations_as_code automations_as_code_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.automations_as_code
    ADD CONSTRAINT automations_as_code_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE CASCADE;


--
-- Name: automations_as_code automations_as_code_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.automations_as_code
    ADD CONSTRAINT automations_as_code_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: built_in_automation_resets built_in_automation_resets_account_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.built_in_automation_resets
    ADD CONSTRAINT built_in_automation_resets_account_id_fkey FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE SET NULL;


--
-- Name: canvas_memories canvas_memories_canvas_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.canvas_memories
    ADD CONSTRAINT canvas_memories_canvas_id_fkey FOREIGN KEY (canvas_id) REFERENCES public.workflows(id) ON DELETE CASCADE;


--
-- Name: canvas_subscriptions canvas_subscriptions_source_canvas_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.canvas_subscriptions
    ADD CONSTRAINT canvas_subscriptions_source_canvas_id_fkey FOREIGN KEY (source_canvas_id) REFERENCES public.workflows(id) ON DELETE CASCADE;


--
-- Name: canvas_subscriptions canvas_subscriptions_target_canvas_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.canvas_subscriptions
    ADD CONSTRAINT canvas_subscriptions_target_canvas_id_fkey FOREIGN KEY (target_canvas_id) REFERENCES public.workflows(id) ON DELETE CASCADE;


--
-- Name: canvas_subscriptions canvas_subscriptions_target_canvas_id_target_node_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.canvas_subscriptions
    ADD CONSTRAINT canvas_subscriptions_target_canvas_id_target_node_id_fkey FOREIGN KEY (target_canvas_id, target_node_id) REFERENCES public.workflow_nodes(workflow_id, node_id) ON DELETE CASCADE;


--
-- Name: cli_device_sessions cli_device_sessions_account_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cli_device_sessions
    ADD CONSTRAINT cli_device_sessions_account_id_fkey FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: cli_refresh_tokens cli_refresh_tokens_session_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cli_refresh_tokens
    ADD CONSTRAINT cli_refresh_tokens_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.cli_device_sessions(id) ON DELETE CASCADE;


--
-- Name: cli_workspace_onboardings cli_workspace_onboardings_account_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cli_workspace_onboardings
    ADD CONSTRAINT cli_workspace_onboardings_account_id_fkey FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: cli_workspace_onboardings cli_workspace_onboardings_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cli_workspace_onboardings
    ADD CONSTRAINT cli_workspace_onboardings_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: cli_workspace_onboardings cli_workspace_onboardings_session_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cli_workspace_onboardings
    ADD CONSTRAINT cli_workspace_onboardings_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.cli_device_sessions(id) ON DELETE CASCADE;


--
-- Name: cursor_connections cursor_connections_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cursor_connections
    ADD CONSTRAINT cursor_connections_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: cursor_connections cursor_connections_owner_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cursor_connections
    ADD CONSTRAINT cursor_connections_owner_user_id_fkey FOREIGN KEY (owner_user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: cursor_login_attempt_ids cursor_login_attempt_ids_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cursor_login_attempt_ids
    ADD CONSTRAINT cursor_login_attempt_ids_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: cursor_login_attempt_ids cursor_login_attempt_ids_owner_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cursor_login_attempt_ids
    ADD CONSTRAINT cursor_login_attempt_ids_owner_user_id_fkey FOREIGN KEY (owner_user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: factories factories_assistant_canvas_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factories
    ADD CONSTRAINT factories_assistant_canvas_id_fkey FOREIGN KEY (assistant_canvas_id) REFERENCES public.workflows(id) ON DELETE SET NULL;


--
-- Name: factories factories_planning_auto_start_line_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factories
    ADD CONSTRAINT factories_planning_auto_start_line_id_fkey FOREIGN KEY (planning_auto_start_line_id) REFERENCES public.factory_lines(id) ON DELETE SET NULL;


--
-- Name: factory_agent_resource_secrets factory_agent_resource_secrets_resource_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_agent_resource_secrets
    ADD CONSTRAINT factory_agent_resource_secrets_resource_id_fkey FOREIGN KEY (resource_id) REFERENCES public.factory_agent_resources(id) ON DELETE CASCADE;


--
-- Name: factory_agent_resources factory_agent_resources_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_agent_resources
    ADD CONSTRAINT factory_agent_resources_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: factory_agent_resources factory_agent_resources_oauth_connected_by_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_agent_resources
    ADD CONSTRAINT factory_agent_resources_oauth_connected_by_fkey FOREIGN KEY (oauth_connected_by) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: factory_agent_resources factory_agent_resources_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_agent_resources
    ADD CONSTRAINT factory_agent_resources_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE RESTRICT;


--
-- Name: factory_assignment_rotations factory_assignment_rotations_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_assignment_rotations
    ADD CONSTRAINT factory_assignment_rotations_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE CASCADE;


--
-- Name: factory_claude_connections factory_claude_connections_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_claude_connections
    ADD CONSTRAINT factory_claude_connections_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: factory_claude_connections factory_claude_connections_owner_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_claude_connections
    ADD CONSTRAINT factory_claude_connections_owner_user_id_fkey FOREIGN KEY (owner_user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: factory_claude_run_leases factory_claude_run_leases_connection_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_claude_run_leases
    ADD CONSTRAINT factory_claude_run_leases_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES public.factory_claude_connections(id) ON DELETE CASCADE;


--
-- Name: factory_claude_run_leases factory_claude_run_leases_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_claude_run_leases
    ADD CONSTRAINT factory_claude_run_leases_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: factory_claude_run_leases factory_claude_run_leases_task_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_claude_run_leases
    ADD CONSTRAINT factory_claude_run_leases_task_id_fkey FOREIGN KEY (task_id) REFERENCES public.runner_tasks(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;


--
-- Name: factory_codex_connections factory_codex_connections_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_codex_connections
    ADD CONSTRAINT factory_codex_connections_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: factory_codex_connections factory_codex_connections_owner_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_codex_connections
    ADD CONSTRAINT factory_codex_connections_owner_user_id_fkey FOREIGN KEY (owner_user_id) REFERENCES public.users(id) ON DELETE RESTRICT;


--
-- Name: factory_codex_leases factory_codex_leases_connection_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_codex_leases
    ADD CONSTRAINT factory_codex_leases_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES public.factory_codex_connections(id) ON DELETE CASCADE;


--
-- Name: factory_codex_leases factory_codex_leases_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_codex_leases
    ADD CONSTRAINT factory_codex_leases_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: factory_configuration_automations factory_configuration_automations_canvas_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_configuration_automations
    ADD CONSTRAINT factory_configuration_automations_canvas_id_fkey FOREIGN KEY (canvas_id) REFERENCES public.workflows(id) ON DELETE CASCADE;


--
-- Name: factory_configuration_automations factory_configuration_automations_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_configuration_automations
    ADD CONSTRAINT factory_configuration_automations_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE CASCADE;


--
-- Name: factory_configuration_automations factory_configuration_automations_line_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_configuration_automations
    ADD CONSTRAINT factory_configuration_automations_line_id_fkey FOREIGN KEY (line_id) REFERENCES public.factory_lines(id) ON DELETE CASCADE;


--
-- Name: factory_configuration_automations factory_configuration_automations_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_configuration_automations
    ADD CONSTRAINT factory_configuration_automations_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: factory_configuration_sources factory_configuration_sources_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_configuration_sources
    ADD CONSTRAINT factory_configuration_sources_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE CASCADE;


--
-- Name: factory_configuration_sync_attempts factory_configuration_sync_attempts_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_configuration_sync_attempts
    ADD CONSTRAINT factory_configuration_sync_attempts_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE CASCADE;


--
-- Name: factory_configuration_webhook_deliveries factory_configuration_webhook_deliveries_webhook_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_configuration_webhook_deliveries
    ADD CONSTRAINT factory_configuration_webhook_deliveries_webhook_id_fkey FOREIGN KEY (webhook_id) REFERENCES public.webhooks(id) ON DELETE CASCADE;


--
-- Name: factory_cursor_run_leases factory_cursor_run_leases_connection_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_cursor_run_leases
    ADD CONSTRAINT factory_cursor_run_leases_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES public.cursor_connections(id) ON DELETE CASCADE;


--
-- Name: factory_cursor_run_leases factory_cursor_run_leases_task_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_cursor_run_leases
    ADD CONSTRAINT factory_cursor_run_leases_task_id_fkey FOREIGN KEY (task_id) REFERENCES public.runner_tasks(id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED;


--
-- Name: factory_intakes factory_intakes_canvas_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_intakes
    ADD CONSTRAINT factory_intakes_canvas_id_fkey FOREIGN KEY (canvas_id) REFERENCES public.workflows(id) ON DELETE RESTRICT;


--
-- Name: factory_intakes factory_intakes_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_intakes
    ADD CONSTRAINT factory_intakes_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: factory_lines factory_lines_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_lines
    ADD CONSTRAINT factory_lines_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: factory_planning_session_activities factory_planning_session_activities_session_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_planning_session_activities
    ADD CONSTRAINT factory_planning_session_activities_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.factory_planning_sessions(id) ON DELETE CASCADE;


--
-- Name: factory_planning_session_messages factory_planning_session_messages_activity_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_planning_session_messages
    ADD CONSTRAINT factory_planning_session_messages_activity_id_fkey FOREIGN KEY (activity_id) REFERENCES public.factory_planning_session_activities(id) ON DELETE SET NULL;


--
-- Name: factory_planning_session_messages factory_planning_session_messages_session_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_planning_session_messages
    ADD CONSTRAINT factory_planning_session_messages_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.factory_planning_sessions(id) ON DELETE CASCADE;


--
-- Name: factory_planning_session_messages factory_planning_session_messages_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_planning_session_messages
    ADD CONSTRAINT factory_planning_session_messages_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: factory_planning_session_work_orders factory_planning_session_work_orders_session_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_planning_session_work_orders
    ADD CONSTRAINT factory_planning_session_work_orders_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.factory_planning_sessions(id) ON DELETE CASCADE;


--
-- Name: factory_planning_session_work_orders factory_planning_session_work_orders_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_planning_session_work_orders
    ADD CONSTRAINT factory_planning_session_work_orders_work_order_id_fkey FOREIGN KEY (work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE RESTRICT;


--
-- Name: factory_planning_sessions factory_planning_sessions_created_by_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_planning_sessions
    ADD CONSTRAINT factory_planning_sessions_created_by_user_id_fkey FOREIGN KEY (created_by_user_id) REFERENCES public.users(id) ON DELETE RESTRICT;


--
-- Name: factory_planning_sessions factory_planning_sessions_draft_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_planning_sessions
    ADD CONSTRAINT factory_planning_sessions_draft_work_order_id_fkey FOREIGN KEY (draft_work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE SET NULL;


--
-- Name: factory_planning_sessions factory_planning_sessions_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_planning_sessions
    ADD CONSTRAINT factory_planning_sessions_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: factory_pr_feedback_handlers factory_pr_feedback_handlers_canvas_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pr_feedback_handlers
    ADD CONSTRAINT factory_pr_feedback_handlers_canvas_id_fkey FOREIGN KEY (canvas_id) REFERENCES public.workflows(id) ON DELETE RESTRICT;


--
-- Name: factory_pr_feedback_handlers factory_pr_feedback_handlers_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pr_feedback_handlers
    ADD CONSTRAINT factory_pr_feedback_handlers_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: factory_pull_request_revisions factory_pull_request_revisions_pull_request_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pull_request_revisions
    ADD CONSTRAINT factory_pull_request_revisions_pull_request_id_fkey FOREIGN KEY (pull_request_id) REFERENCES public.factory_pull_requests(id) ON DELETE RESTRICT;


--
-- Name: factory_pull_request_runs factory_pull_request_runs_feedback_handler_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pull_request_runs
    ADD CONSTRAINT factory_pull_request_runs_feedback_handler_id_fkey FOREIGN KEY (feedback_handler_id) REFERENCES public.factory_pr_feedback_handlers(id) ON DELETE SET NULL;


--
-- Name: factory_pull_request_runs factory_pull_request_runs_pull_request_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pull_request_runs
    ADD CONSTRAINT factory_pull_request_runs_pull_request_id_fkey FOREIGN KEY (pull_request_id) REFERENCES public.factory_pull_requests(id) ON DELETE RESTRICT;


--
-- Name: factory_pull_request_runs factory_pull_request_runs_revision_fk; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pull_request_runs
    ADD CONSTRAINT factory_pull_request_runs_revision_fk FOREIGN KEY (revision_id, pull_request_id) REFERENCES public.factory_pull_request_revisions(id, pull_request_id);


--
-- Name: factory_pull_request_runs factory_pull_request_runs_run_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pull_request_runs
    ADD CONSTRAINT factory_pull_request_runs_run_id_fkey FOREIGN KEY (run_id) REFERENCES public.workflow_runs(id) ON DELETE RESTRICT;


--
-- Name: factory_pull_requests factory_pull_requests_active_mutation_run_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pull_requests
    ADD CONSTRAINT factory_pull_requests_active_mutation_run_id_fkey FOREIGN KEY (active_mutation_run_id) REFERENCES public.workflow_runs(id) ON DELETE SET NULL;


--
-- Name: factory_pull_requests factory_pull_requests_current_revision_fk; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pull_requests
    ADD CONSTRAINT factory_pull_requests_current_revision_fk FOREIGN KEY (current_revision_id) REFERENCES public.factory_pull_request_revisions(id) ON DELETE RESTRICT;


--
-- Name: factory_pull_requests factory_pull_requests_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pull_requests
    ADD CONSTRAINT factory_pull_requests_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: factory_pull_requests factory_pull_requests_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pull_requests
    ADD CONSTRAINT factory_pull_requests_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE RESTRICT;


--
-- Name: factory_pull_requests factory_pull_requests_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_pull_requests
    ADD CONSTRAINT factory_pull_requests_work_order_id_fkey FOREIGN KEY (work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE RESTRICT;


--
-- Name: factory_run_assignments factory_run_assignments_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_run_assignments
    ADD CONSTRAINT factory_run_assignments_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE CASCADE;


--
-- Name: factory_run_assignments factory_run_assignments_run_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_run_assignments
    ADD CONSTRAINT factory_run_assignments_run_id_fkey FOREIGN KEY (run_id) REFERENCES public.workflow_runs(id) ON DELETE CASCADE;


--
-- Name: factory_task_labels factory_task_labels_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_task_labels
    ADD CONSTRAINT factory_task_labels_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE CASCADE;


--
-- Name: factory_velocity_repository_merges factory_velocity_repository_merges_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_velocity_repository_merges
    ADD CONSTRAINT factory_velocity_repository_merges_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE CASCADE;


--
-- Name: factory_velocity_repository_merges factory_velocity_repository_merges_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_velocity_repository_merges
    ADD CONSTRAINT factory_velocity_repository_merges_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE RESTRICT;


--
-- Name: factory_velocity_syncs factory_velocity_syncs_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_velocity_syncs
    ADD CONSTRAINT factory_velocity_syncs_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE CASCADE;


--
-- Name: factory_work_order_artifact_versions factory_work_order_artifact_versions_artifact_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_artifact_versions
    ADD CONSTRAINT factory_work_order_artifact_versions_artifact_id_fkey FOREIGN KEY (artifact_id) REFERENCES public.factory_work_order_artifacts(id) ON DELETE CASCADE;


--
-- Name: factory_work_order_artifact_versions factory_work_order_artifact_versions_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_artifact_versions
    ADD CONSTRAINT factory_work_order_artifact_versions_work_order_id_fkey FOREIGN KEY (work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE CASCADE;


--
-- Name: factory_work_order_artifacts factory_work_order_artifacts_created_by_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_artifacts
    ADD CONSTRAINT factory_work_order_artifacts_created_by_id_fkey FOREIGN KEY (created_by_id) REFERENCES public.users(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_artifacts factory_work_order_artifacts_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_artifacts
    ADD CONSTRAINT factory_work_order_artifacts_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_artifacts factory_work_order_artifacts_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_artifacts
    ADD CONSTRAINT factory_work_order_artifacts_work_order_id_fkey FOREIGN KEY (work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_assignees factory_work_order_assignees_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_assignees
    ADD CONSTRAINT factory_work_order_assignees_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_assignees factory_work_order_assignees_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_assignees
    ADD CONSTRAINT factory_work_order_assignees_work_order_id_fkey FOREIGN KEY (work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_attached_runs factory_work_order_attached_runs_run_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_attached_runs
    ADD CONSTRAINT factory_work_order_attached_runs_run_id_fkey FOREIGN KEY (run_id) REFERENCES public.workflow_runs(id) ON DELETE CASCADE;


--
-- Name: factory_work_order_attached_runs factory_work_order_attached_runs_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_attached_runs
    ADD CONSTRAINT factory_work_order_attached_runs_work_order_id_fkey FOREIGN KEY (work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE CASCADE;


--
-- Name: factory_work_order_checks factory_work_order_checks_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_checks
    ADD CONSTRAINT factory_work_order_checks_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_checks factory_work_order_checks_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_checks
    ADD CONSTRAINT factory_work_order_checks_work_order_id_fkey FOREIGN KEY (work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_comment_mentions factory_work_order_comment_mentions_comment_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_comment_mentions
    ADD CONSTRAINT factory_work_order_comment_mentions_comment_id_fkey FOREIGN KEY (comment_id) REFERENCES public.factory_work_order_comments(id) ON DELETE CASCADE;


--
-- Name: factory_work_order_comment_mentions factory_work_order_comment_mentions_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_comment_mentions
    ADD CONSTRAINT factory_work_order_comment_mentions_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: factory_work_order_comments factory_work_order_comments_author_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_comments
    ADD CONSTRAINT factory_work_order_comments_author_user_id_fkey FOREIGN KEY (author_user_id) REFERENCES public.users(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_comments factory_work_order_comments_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_comments
    ADD CONSTRAINT factory_work_order_comments_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_comments factory_work_order_comments_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_comments
    ADD CONSTRAINT factory_work_order_comments_work_order_id_fkey FOREIGN KEY (work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_events factory_work_order_events_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_events
    ADD CONSTRAINT factory_work_order_events_work_order_id_fkey FOREIGN KEY (work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_executions factory_work_order_executions_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_executions
    ADD CONSTRAINT factory_work_order_executions_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_executions factory_work_order_executions_line_dispatch_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_executions
    ADD CONSTRAINT factory_work_order_executions_line_dispatch_id_fkey FOREIGN KEY (line_dispatch_id) REFERENCES public.factory_work_order_line_dispatches(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_executions factory_work_order_executions_line_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_executions
    ADD CONSTRAINT factory_work_order_executions_line_id_fkey FOREIGN KEY (line_id) REFERENCES public.factory_lines(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_executions factory_work_order_executions_run_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_executions
    ADD CONSTRAINT factory_work_order_executions_run_id_fkey FOREIGN KEY (run_id) REFERENCES public.workflow_runs(id) ON DELETE SET NULL;


--
-- Name: factory_work_order_executions factory_work_order_executions_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_executions
    ADD CONSTRAINT factory_work_order_executions_work_order_id_fkey FOREIGN KEY (work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_labels factory_work_order_labels_factory_id_label_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_labels
    ADD CONSTRAINT factory_work_order_labels_factory_id_label_id_fkey FOREIGN KEY (factory_id, label_id) REFERENCES public.factory_task_labels(factory_id, id) ON DELETE CASCADE;


--
-- Name: factory_work_order_labels factory_work_order_labels_factory_id_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_labels
    ADD CONSTRAINT factory_work_order_labels_factory_id_work_order_id_fkey FOREIGN KEY (factory_id, work_order_id) REFERENCES public.factory_work_orders(factory_id, id) ON DELETE CASCADE;


--
-- Name: factory_work_order_line_dispatches factory_work_order_line_dispatches_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_line_dispatches
    ADD CONSTRAINT factory_work_order_line_dispatches_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_line_dispatches factory_work_order_line_dispatches_line_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_line_dispatches
    ADD CONSTRAINT factory_work_order_line_dispatches_line_id_fkey FOREIGN KEY (line_id) REFERENCES public.factory_lines(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_line_dispatches factory_work_order_line_dispatches_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_line_dispatches
    ADD CONSTRAINT factory_work_order_line_dispatches_work_order_id_fkey FOREIGN KEY (work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_queue_items factory_work_order_queue_items_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_queue_items
    ADD CONSTRAINT factory_work_order_queue_items_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_queue_items factory_work_order_queue_items_line_dispatch_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_queue_items
    ADD CONSTRAINT factory_work_order_queue_items_line_dispatch_id_fkey FOREIGN KEY (line_dispatch_id) REFERENCES public.factory_work_order_line_dispatches(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_queue_items factory_work_order_queue_items_line_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_queue_items
    ADD CONSTRAINT factory_work_order_queue_items_line_id_fkey FOREIGN KEY (line_id) REFERENCES public.factory_lines(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_queue_items factory_work_order_queue_items_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_queue_items
    ADD CONSTRAINT factory_work_order_queue_items_work_order_id_fkey FOREIGN KEY (work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE RESTRICT;


--
-- Name: factory_work_order_refinement_runs factory_work_order_refinement_runs_run_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_refinement_runs
    ADD CONSTRAINT factory_work_order_refinement_runs_run_id_fkey FOREIGN KEY (run_id) REFERENCES public.workflow_runs(id) ON DELETE CASCADE;


--
-- Name: factory_work_order_refinement_runs factory_work_order_refinement_runs_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_order_refinement_runs
    ADD CONSTRAINT factory_work_order_refinement_runs_work_order_id_fkey FOREIGN KEY (work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE CASCADE;


--
-- Name: factory_work_orders factory_work_orders_auto_start_line_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_orders
    ADD CONSTRAINT factory_work_orders_auto_start_line_id_fkey FOREIGN KEY (auto_start_line_id) REFERENCES public.factory_lines(id) ON DELETE SET NULL;


--
-- Name: factory_work_orders factory_work_orders_created_by_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_orders
    ADD CONSTRAINT factory_work_orders_created_by_id_fkey FOREIGN KEY (created_by_id) REFERENCES public.users(id) ON DELETE RESTRICT;


--
-- Name: factory_work_orders factory_work_orders_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_orders
    ADD CONSTRAINT factory_work_orders_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: factory_work_orders factory_work_orders_source_run_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.factory_work_orders
    ADD CONSTRAINT factory_work_orders_source_run_id_fkey FOREIGN KEY (source_run_id) REFERENCES public.workflow_runs(id) ON DELETE SET NULL;


--
-- Name: files files_created_by_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.files
    ADD CONSTRAINT files_created_by_id_fkey FOREIGN KEY (created_by_id) REFERENCES public.users(id) ON DELETE RESTRICT;


--
-- Name: files files_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.files
    ADD CONSTRAINT files_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: files files_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.files
    ADD CONSTRAINT files_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE RESTRICT;


--
-- Name: files files_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.files
    ADD CONSTRAINT files_work_order_id_fkey FOREIGN KEY (work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE RESTRICT;


--
-- Name: workflow_node_execution_kvs fk_wnek_workflow; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_execution_kvs
    ADD CONSTRAINT fk_wnek_workflow FOREIGN KEY (workflow_id) REFERENCES public.workflows(id);


--
-- Name: workflow_node_execution_kvs fk_wnek_workflow_node; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_execution_kvs
    ADD CONSTRAINT fk_wnek_workflow_node FOREIGN KEY (workflow_id, node_id) REFERENCES public.workflow_nodes(workflow_id, node_id);


--
-- Name: workflow_events fk_workflow_events_workflow_node; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_events
    ADD CONSTRAINT fk_workflow_events_workflow_node FOREIGN KEY (workflow_id, node_id) REFERENCES public.workflow_nodes(workflow_id, node_id);


--
-- Name: workflow_node_executions fk_workflow_node_executions_workflow_node; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_executions
    ADD CONSTRAINT fk_workflow_node_executions_workflow_node FOREIGN KEY (workflow_id, node_id) REFERENCES public.workflow_nodes(workflow_id, node_id);


--
-- Name: workflow_node_queue_items fk_workflow_node_queue_items_workflow_node; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_queue_items
    ADD CONSTRAINT fk_workflow_node_queue_items_workflow_node FOREIGN KEY (workflow_id, node_id) REFERENCES public.workflow_nodes(workflow_id, node_id);


--
-- Name: workflow_node_requests fk_workflow_node_requests_workflow_node; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_requests
    ADD CONSTRAINT fk_workflow_node_requests_workflow_node FOREIGN KEY (workflow_id, node_id) REFERENCES public.workflow_nodes(workflow_id, node_id);


--
-- Name: workflow_runs fk_workflow_runs_workflow_node; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_runs
    ADD CONSTRAINT fk_workflow_runs_workflow_node FOREIGN KEY (workflow_id, node_id) REFERENCES public.workflow_nodes(workflow_id, node_id);


--
-- Name: github_app_manifest_attempts github_app_manifest_attempts_integration_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.github_app_manifest_attempts
    ADD CONSTRAINT github_app_manifest_attempts_integration_id_fkey FOREIGN KEY (integration_id) REFERENCES public.app_installations(id) ON DELETE CASCADE;


--
-- Name: hosted_usage_alerts hosted_usage_alerts_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.hosted_usage_alerts
    ADD CONSTRAINT hosted_usage_alerts_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: installation_admin_organization_pins installation_admin_organization_pins_account_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.installation_admin_organization_pins
    ADD CONSTRAINT installation_admin_organization_pins_account_id_fkey FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: installation_admin_organization_pins installation_admin_organization_pins_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.installation_admin_organization_pins
    ADD CONSTRAINT installation_admin_organization_pins_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: installation_licenses installation_licenses_installed_by_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.installation_licenses
    ADD CONSTRAINT installation_licenses_installed_by_fkey FOREIGN KEY (installed_by) REFERENCES public.accounts(id) ON DELETE SET NULL;


--
-- Name: organization_billing_checkouts organization_billing_checkouts_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_billing_checkouts
    ADD CONSTRAINT organization_billing_checkouts_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: organization_billing_plans organization_billing_plans_plan_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_billing_plans
    ADD CONSTRAINT organization_billing_plans_plan_id_fkey FOREIGN KEY (plan_id) REFERENCES public.billing_plans(id);


--
-- Name: organization_domains organization_domains_created_by_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_domains
    ADD CONSTRAINT organization_domains_created_by_fkey FOREIGN KEY (created_by) REFERENCES public.accounts(id);


--
-- Name: organization_domains organization_domains_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_domains
    ADD CONSTRAINT organization_domains_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: organization_domains organization_domains_verified_by_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_domains
    ADD CONSTRAINT organization_domains_verified_by_fkey FOREIGN KEY (verified_by) REFERENCES public.accounts(id);


--
-- Name: organization_enterprise_features organization_enterprise_features_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_enterprise_features
    ADD CONSTRAINT organization_enterprise_features_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: organization_feature_grants organization_feature_grants_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_feature_grants
    ADD CONSTRAINT organization_feature_grants_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: organization_hosted_model_allowlists organization_hosted_model_allowlists_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_hosted_model_allowlists
    ADD CONSTRAINT organization_hosted_model_allowlists_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: organization_invitation_replaced_tokens organization_invitation_replaced_tokens_invitation_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_invitation_replaced_tokens
    ADD CONSTRAINT organization_invitation_replaced_tokens_invitation_id_fkey FOREIGN KEY (invitation_id) REFERENCES public.organization_invitations(id) ON DELETE CASCADE;


--
-- Name: organization_invitation_sends organization_invitation_sends_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_invitation_sends
    ADD CONSTRAINT organization_invitation_sends_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: organization_invitations organization_invitations_accepted_by_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_invitations
    ADD CONSTRAINT organization_invitations_accepted_by_fkey FOREIGN KEY (accepted_by) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: organization_invitations organization_invitations_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_invitations
    ADD CONSTRAINT organization_invitations_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: organization_invite_links organization_invite_links_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_invite_links
    ADD CONSTRAINT organization_invite_links_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: organization_payment_method_observations organization_payment_method_observations_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_payment_method_observations
    ADD CONSTRAINT organization_payment_method_observations_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: organization_seat_limit_overrides organization_seat_limit_overrides_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_seat_limit_overrides
    ADD CONSTRAINT organization_seat_limit_overrides_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: organization_seat_purchases organization_seat_purchases_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_seat_purchases
    ADD CONSTRAINT organization_seat_purchases_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: organization_seat_purchases organization_seat_purchases_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_seat_purchases
    ADD CONSTRAINT organization_seat_purchases_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: organization_suspension_events organization_suspension_events_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organization_suspension_events
    ADD CONSTRAINT organization_suspension_events_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: organizations organizations_created_by_account_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.organizations
    ADD CONSTRAINT organizations_created_by_account_id_fkey FOREIGN KEY (created_by_account_id) REFERENCES public.accounts(id);


--
-- Name: review_request_publications review_request_publications_integration_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.review_request_publications
    ADD CONSTRAINT review_request_publications_integration_id_fkey FOREIGN KEY (integration_id) REFERENCES public.app_installations(id) ON DELETE CASCADE;


--
-- Name: runner_credentials runner_credentials_runner_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runner_credentials
    ADD CONSTRAINT runner_credentials_runner_id_fkey FOREIGN KEY (runner_id) REFERENCES public.runners(id) ON DELETE CASCADE;


--
-- Name: runner_fleets runner_fleets_scope_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runner_fleets
    ADD CONSTRAINT runner_fleets_scope_id_fkey FOREIGN KEY (scope_id) REFERENCES public.organizations(id) ON DELETE RESTRICT;


--
-- Name: runner_registrations runner_registrations_runner_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runner_registrations
    ADD CONSTRAINT runner_registrations_runner_id_fkey FOREIGN KEY (runner_id) REFERENCES public.runners(id) ON DELETE CASCADE;


--
-- Name: runner_task_log_lifecycles runner_task_log_lifecycles_task_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runner_task_log_lifecycles
    ADD CONSTRAINT runner_task_log_lifecycles_task_id_fkey FOREIGN KEY (task_id) REFERENCES public.runner_tasks(id) ON DELETE CASCADE;


--
-- Name: runner_tasks runner_tasks_fleet_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runner_tasks
    ADD CONSTRAINT runner_tasks_fleet_id_fkey FOREIGN KEY (fleet_id) REFERENCES public.runner_fleets(id) ON DELETE RESTRICT;


--
-- Name: runner_tasks runner_tasks_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runner_tasks
    ADD CONSTRAINT runner_tasks_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE RESTRICT;


--
-- Name: runner_tasks runner_tasks_runner_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runner_tasks
    ADD CONSTRAINT runner_tasks_runner_id_fkey FOREIGN KEY (runner_id) REFERENCES public.runners(id) ON DELETE RESTRICT;


--
-- Name: runners runners_fleet_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.runners
    ADD CONSTRAINT runners_fleet_id_fkey FOREIGN KEY (fleet_id) REFERENCES public.runner_fleets(id) ON DELETE RESTRICT;


--
-- Name: scim_tokens scim_tokens_connection_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scim_tokens
    ADD CONSTRAINT scim_tokens_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES public.sso_connections(id) ON DELETE CASCADE;


--
-- Name: scim_tokens scim_tokens_created_by_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.scim_tokens
    ADD CONSTRAINT scim_tokens_created_by_fkey FOREIGN KEY (created_by) REFERENCES public.accounts(id);


--
-- Name: sso_connections sso_connections_created_by_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_connections
    ADD CONSTRAINT sso_connections_created_by_fkey FOREIGN KEY (created_by) REFERENCES public.accounts(id);


--
-- Name: sso_connections sso_connections_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_connections
    ADD CONSTRAINT sso_connections_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: sso_identities sso_identities_account_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_identities
    ADD CONSTRAINT sso_identities_account_id_fkey FOREIGN KEY (account_id) REFERENCES public.accounts(id);


--
-- Name: sso_identities sso_identities_connection_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_identities
    ADD CONSTRAINT sso_identities_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES public.sso_connections(id) ON DELETE CASCADE;


--
-- Name: sso_identities sso_identities_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_identities
    ADD CONSTRAINT sso_identities_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: sso_identities sso_identities_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_identities
    ADD CONSTRAINT sso_identities_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: sso_identity_sessions sso_identity_sessions_connection_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_identity_sessions
    ADD CONSTRAINT sso_identity_sessions_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES public.sso_connections(id) ON DELETE CASCADE;


--
-- Name: sso_identity_sessions sso_identity_sessions_identity_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_identity_sessions
    ADD CONSTRAINT sso_identity_sessions_identity_id_fkey FOREIGN KEY (identity_id) REFERENCES public.sso_identities(id) ON DELETE CASCADE;


--
-- Name: sso_logout_replays sso_logout_replays_connection_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_logout_replays
    ADD CONSTRAINT sso_logout_replays_connection_id_fkey FOREIGN KEY (connection_id) REFERENCES public.sso_connections(id) ON DELETE CASCADE;


--
-- Name: task_chat_attachments task_chat_attachments_file_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_chat_attachments
    ADD CONSTRAINT task_chat_attachments_file_id_fkey FOREIGN KEY (file_id) REFERENCES public.files(id) ON DELETE CASCADE;


--
-- Name: task_chat_attachments task_chat_attachments_message_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_chat_attachments
    ADD CONSTRAINT task_chat_attachments_message_id_fkey FOREIGN KEY (message_id) REFERENCES public.task_chat_messages(id) ON DELETE CASCADE;


--
-- Name: task_chat_messages task_chat_messages_author_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_chat_messages
    ADD CONSTRAINT task_chat_messages_author_user_id_fkey FOREIGN KEY (author_user_id) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: task_chat_messages task_chat_messages_chat_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_chat_messages
    ADD CONSTRAINT task_chat_messages_chat_id_fkey FOREIGN KEY (chat_id) REFERENCES public.task_chats(id) ON DELETE CASCADE;


--
-- Name: task_chat_run_requests task_chat_run_requests_chat_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_chat_run_requests
    ADD CONSTRAINT task_chat_run_requests_chat_id_fkey FOREIGN KEY (chat_id) REFERENCES public.task_chats(id) ON DELETE CASCADE;


--
-- Name: task_chats task_chats_canvas_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_chats
    ADD CONSTRAINT task_chats_canvas_id_fkey FOREIGN KEY (canvas_id) REFERENCES public.workflows(id) ON DELETE SET NULL;


--
-- Name: task_chats task_chats_canvas_run_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_chats
    ADD CONSTRAINT task_chats_canvas_run_id_fkey FOREIGN KEY (canvas_run_id) REFERENCES public.workflow_runs(id) ON DELETE SET NULL;


--
-- Name: task_chats task_chats_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_chats
    ADD CONSTRAINT task_chats_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE CASCADE;


--
-- Name: task_chats task_chats_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_chats
    ADD CONSTRAINT task_chats_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: task_chats task_chats_work_order_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_chats
    ADD CONSTRAINT task_chats_work_order_id_fkey FOREIGN KEY (work_order_id) REFERENCES public.factory_work_orders(id) ON DELETE CASCADE;


--
-- Name: usage_price_book_rates usage_price_book_rates_version_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.usage_price_book_rates
    ADD CONSTRAINT usage_price_book_rates_version_fkey FOREIGN KEY (version) REFERENCES public.usage_price_books(version);


--
-- Name: user_api_tokens user_api_tokens_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_api_tokens
    ADD CONSTRAINT user_api_tokens_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: user_canvas_preferences user_canvas_preferences_canvas_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_canvas_preferences
    ADD CONSTRAINT user_canvas_preferences_canvas_id_fkey FOREIGN KEY (canvas_id) REFERENCES public.workflows(id) ON DELETE CASCADE;


--
-- Name: user_canvas_preferences user_canvas_preferences_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_canvas_preferences
    ADD CONSTRAINT user_canvas_preferences_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: user_canvas_preferences user_canvas_preferences_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_canvas_preferences
    ADD CONSTRAINT user_canvas_preferences_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: user_last_locations user_last_locations_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_last_locations
    ADD CONSTRAINT user_last_locations_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: user_last_locations user_last_locations_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_last_locations
    ADD CONSTRAINT user_last_locations_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: user_notification_settings user_notification_settings_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_notification_settings
    ADD CONSTRAINT user_notification_settings_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: user_notification_settings user_notification_settings_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.user_notification_settings
    ADD CONSTRAINT user_notification_settings_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: users users_account_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_account_id_fkey FOREIGN KEY (account_id) REFERENCES public.accounts(id);


--
-- Name: users users_created_by_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_created_by_fkey FOREIGN KEY (created_by) REFERENCES public.users(id);


--
-- Name: users users_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id);


--
-- Name: vcs_provider_integration_bindings vcs_provider_integration_bindings_installation_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_integration_bindings
    ADD CONSTRAINT vcs_provider_integration_bindings_installation_fkey FOREIGN KEY (provider, installation_id) REFERENCES public.vcs_provider_installations(provider, installation_id) ON DELETE CASCADE;


--
-- Name: vcs_provider_integration_bindings vcs_provider_integration_bindings_integration_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_integration_bindings
    ADD CONSTRAINT vcs_provider_integration_bindings_integration_id_fkey FOREIGN KEY (integration_id) REFERENCES public.app_installations(id) ON DELETE CASCADE;


--
-- Name: vcs_provider_integration_bindings vcs_provider_integration_bindings_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_integration_bindings
    ADD CONSTRAINT vcs_provider_integration_bindings_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: vcs_provider_integration_repositories vcs_provider_integration_repositories_binding_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_integration_repositories
    ADD CONSTRAINT vcs_provider_integration_repositories_binding_fkey FOREIGN KEY (integration_id) REFERENCES public.vcs_provider_integration_bindings(integration_id) ON DELETE CASCADE;


--
-- Name: vcs_provider_integration_repositories vcs_provider_integration_repositories_repository_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_integration_repositories
    ADD CONSTRAINT vcs_provider_integration_repositories_repository_fkey FOREIGN KEY (provider, repository_id) REFERENCES public.vcs_provider_repositories(provider, repository_id) ON DELETE CASCADE;


--
-- Name: vcs_provider_repositories vcs_provider_repositories_installation_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_repositories
    ADD CONSTRAINT vcs_provider_repositories_installation_fkey FOREIGN KEY (provider, installation_id) REFERENCES public.vcs_provider_installations(provider, installation_id) ON DELETE CASCADE;


--
-- Name: vcs_provider_repository_collaborators vcs_provider_repository_collaborators_repository_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_repository_collaborators
    ADD CONSTRAINT vcs_provider_repository_collaborators_repository_fkey FOREIGN KEY (provider, repository_id) REFERENCES public.vcs_provider_repositories(provider, repository_id) ON DELETE CASCADE;


--
-- Name: vcs_provider_repository_sync_jobs vcs_provider_repository_sync_jobs_repository_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vcs_provider_repository_sync_jobs
    ADD CONSTRAINT vcs_provider_repository_sync_jobs_repository_fkey FOREIGN KEY (provider, repository_id) REFERENCES public.vcs_provider_repositories(provider, repository_id) ON DELETE CASCADE;


--
-- Name: webhooks webhooks_app_installation_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.webhooks
    ADD CONSTRAINT webhooks_app_installation_id_fkey FOREIGN KEY (app_installation_id) REFERENCES public.app_installations(id);


--
-- Name: webhooks webhooks_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.webhooks
    ADD CONSTRAINT webhooks_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE CASCADE;


--
-- Name: webhooks webhooks_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.webhooks
    ADD CONSTRAINT webhooks_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: workflow_events workflow_events_execution_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_events
    ADD CONSTRAINT workflow_events_execution_id_fkey FOREIGN KEY (execution_id) REFERENCES public.workflow_node_executions(id) ON DELETE CASCADE;


--
-- Name: workflow_events workflow_events_run_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_events
    ADD CONSTRAINT workflow_events_run_id_fkey FOREIGN KEY (run_id) REFERENCES public.workflow_runs(id);


--
-- Name: workflow_events workflow_events_workflow_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_events
    ADD CONSTRAINT workflow_events_workflow_id_fkey FOREIGN KEY (workflow_id) REFERENCES public.workflows(id);


--
-- Name: workflow_node_execution_kvs workflow_node_execution_kvs_execution_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_execution_kvs
    ADD CONSTRAINT workflow_node_execution_kvs_execution_id_fkey FOREIGN KEY (execution_id) REFERENCES public.workflow_node_executions(id) ON DELETE CASCADE;


--
-- Name: workflow_node_executions workflow_node_executions_event_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_executions
    ADD CONSTRAINT workflow_node_executions_event_id_fkey FOREIGN KEY (event_id) REFERENCES public.workflow_events(id) ON DELETE SET NULL;


--
-- Name: workflow_node_executions workflow_node_executions_previous_execution_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_executions
    ADD CONSTRAINT workflow_node_executions_previous_execution_id_fkey FOREIGN KEY (previous_execution_id) REFERENCES public.workflow_node_executions(id) ON DELETE SET NULL;


--
-- Name: workflow_node_executions workflow_node_executions_root_event_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_executions
    ADD CONSTRAINT workflow_node_executions_root_event_id_fkey FOREIGN KEY (root_event_id) REFERENCES public.workflow_events(id) ON DELETE SET NULL;


--
-- Name: workflow_node_executions workflow_node_executions_run_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_executions
    ADD CONSTRAINT workflow_node_executions_run_id_fkey FOREIGN KEY (run_id) REFERENCES public.workflow_runs(id);


--
-- Name: workflow_node_executions workflow_node_executions_workflow_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_executions
    ADD CONSTRAINT workflow_node_executions_workflow_id_fkey FOREIGN KEY (workflow_id) REFERENCES public.workflows(id);


--
-- Name: workflow_node_queue_items workflow_node_queue_items_event_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_queue_items
    ADD CONSTRAINT workflow_node_queue_items_event_id_fkey FOREIGN KEY (event_id) REFERENCES public.workflow_events(id) ON DELETE SET NULL;


--
-- Name: workflow_node_queue_items workflow_node_queue_items_root_event_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_queue_items
    ADD CONSTRAINT workflow_node_queue_items_root_event_id_fkey FOREIGN KEY (root_event_id) REFERENCES public.workflow_events(id) ON DELETE SET NULL;


--
-- Name: workflow_node_queue_items workflow_node_queue_items_run_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_queue_items
    ADD CONSTRAINT workflow_node_queue_items_run_id_fkey FOREIGN KEY (run_id) REFERENCES public.workflow_runs(id);


--
-- Name: workflow_node_queue_items workflow_node_queue_items_workflow_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_queue_items
    ADD CONSTRAINT workflow_node_queue_items_workflow_id_fkey FOREIGN KEY (workflow_id) REFERENCES public.workflows(id);


--
-- Name: workflow_node_requests workflow_node_requests_execution_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_requests
    ADD CONSTRAINT workflow_node_requests_execution_id_fkey FOREIGN KEY (execution_id) REFERENCES public.workflow_node_executions(id) ON DELETE CASCADE;


--
-- Name: workflow_node_requests workflow_node_requests_workflow_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_node_requests
    ADD CONSTRAINT workflow_node_requests_workflow_id_fkey FOREIGN KEY (workflow_id) REFERENCES public.workflows(id);


--
-- Name: workflow_nodes workflow_nodes_app_installation_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_nodes
    ADD CONSTRAINT workflow_nodes_app_installation_id_fkey FOREIGN KEY (app_installation_id) REFERENCES public.app_installations(id) ON DELETE SET NULL;


--
-- Name: workflow_nodes workflow_nodes_webhook_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_nodes
    ADD CONSTRAINT workflow_nodes_webhook_id_fkey FOREIGN KEY (webhook_id) REFERENCES public.webhooks(id) ON DELETE SET NULL;


--
-- Name: workflow_nodes workflow_nodes_workflow_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_nodes
    ADD CONSTRAINT workflow_nodes_workflow_id_fkey FOREIGN KEY (workflow_id) REFERENCES public.workflows(id);


--
-- Name: workflow_runs workflow_runs_cancelled_by_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_runs
    ADD CONSTRAINT workflow_runs_cancelled_by_fkey FOREIGN KEY (cancelled_by) REFERENCES public.users(id);


--
-- Name: workflow_runs workflow_runs_parent_execution_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_runs
    ADD CONSTRAINT workflow_runs_parent_execution_id_fkey FOREIGN KEY (parent_execution_id) REFERENCES public.workflow_node_executions(id);


--
-- Name: workflow_runs workflow_runs_parent_run_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_runs
    ADD CONSTRAINT workflow_runs_parent_run_id_fkey FOREIGN KEY (parent_run_id) REFERENCES public.workflow_runs(id);


--
-- Name: workflow_runs workflow_runs_parent_workflow_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_runs
    ADD CONSTRAINT workflow_runs_parent_workflow_id_fkey FOREIGN KEY (parent_workflow_id) REFERENCES public.workflows(id);


--
-- Name: workflow_runs workflow_runs_version_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_runs
    ADD CONSTRAINT workflow_runs_version_id_fkey FOREIGN KEY (version_id) REFERENCES public.workflow_versions(id) ON DELETE RESTRICT;


--
-- Name: workflow_runs workflow_runs_workflow_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_runs
    ADD CONSTRAINT workflow_runs_workflow_id_fkey FOREIGN KEY (workflow_id) REFERENCES public.workflows(id) ON DELETE CASCADE;


--
-- Name: workflow_staged_files workflow_staged_files_organization_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_staged_files
    ADD CONSTRAINT workflow_staged_files_organization_id_fkey FOREIGN KEY (organization_id) REFERENCES public.organizations(id) ON DELETE CASCADE;


--
-- Name: workflow_staged_files workflow_staged_files_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_staged_files
    ADD CONSTRAINT workflow_staged_files_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id);


--
-- Name: workflow_staged_files workflow_staged_files_version_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_staged_files
    ADD CONSTRAINT workflow_staged_files_version_id_fkey FOREIGN KEY (base_version_id) REFERENCES public.workflow_versions(id) ON DELETE CASCADE;


--
-- Name: workflow_staged_files workflow_staged_files_workflow_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_staged_files
    ADD CONSTRAINT workflow_staged_files_workflow_id_fkey FOREIGN KEY (workflow_id) REFERENCES public.workflows(id) ON DELETE CASCADE;


--
-- Name: workflow_versions workflow_versions_owner_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_versions
    ADD CONSTRAINT workflow_versions_owner_id_fkey FOREIGN KEY (owner_id) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: workflow_versions workflow_versions_workflow_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflow_versions
    ADD CONSTRAINT workflow_versions_workflow_id_fkey FOREIGN KEY (workflow_id) REFERENCES public.workflows(id) ON DELETE CASCADE;


--
-- Name: workflows workflows_factory_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflows
    ADD CONSTRAINT workflows_factory_id_fkey FOREIGN KEY (factory_id) REFERENCES public.factories(id) ON DELETE RESTRICT;


--
-- Name: workflows workflows_live_version_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workflows
    ADD CONSTRAINT workflows_live_version_id_fkey FOREIGN KEY (live_version_id) REFERENCES public.workflow_versions(id) ON DELETE RESTRICT DEFERRABLE INITIALLY DEFERRED;


--
-- PostgreSQL database dump complete
--

\unrestrict abcdef123

--
-- PostgreSQL database dump
--

\restrict abcdef123

-- Dumped from database version 17.5 (Debian 17.5-1.pgdg130+1)
-- Dumped by pg_dump version 17.11 (Ubuntu 17.11-1.pgdg22.04+2)

SET statement_timeout = 0;
SET lock_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET transaction_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET xmloption = content;
SET client_min_messages = warning;
SET row_security = off;

--
-- Data for Name: schema_migrations; Type: TABLE DATA; Schema: public; Owner: postgres
--

COPY public.schema_migrations (version, dirty) FROM stdin;
20261231220018	f
\.


--
-- PostgreSQL database dump complete
--

\unrestrict abcdef123

--
-- PostgreSQL database dump
--

\restrict abcdef123

-- Dumped from database version 17.5 (Debian 17.5-1.pgdg130+1)
-- Dumped by pg_dump version 17.11 (Ubuntu 17.11-1.pgdg22.04+2)

SET statement_timeout = 0;
SET lock_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET transaction_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET xmloption = content;
SET client_min_messages = warning;
SET row_security = off;

--
-- Data for Name: data_migrations; Type: TABLE DATA; Schema: public; Owner: postgres
--

COPY public.data_migrations (version, dirty) FROM stdin;
20261207161628	f
\.


--
-- PostgreSQL database dump complete
--

\unrestrict abcdef123

