# AxonHub Entity Relationship Diagram (ERD)

## Purpose

This document gives a compact view of AxonHub's data domains and core relationships. It intentionally omits field inventories, database types, defaults, and indexes. The Ent schemas under `internal/ent/schema/` are the source of truth for those implementation details.

## Domain Overview

| Domain | Main entities | Responsibility |
|---|---|---|
| Company (tenant) | Company | Tenant boundary, platform company flag, and suspension state |
| Identity and access | User, Project, UserProject, Role, UserRole, APIKey | Membership, authentication, ownership, and scoped access |
| Provider configuration | Model, Channel, ChannelModelPrice, ChannelModelPriceVersion | Available models, provider connections, and pricing |
| Request lifecycle | Request, RequestExecution, UsageLog | Inbound requests, provider attempts, usage, and cost |
| Request body storage | RequestBodyChunk, RequestBodyChunkRef | Per-project deduplicated body chunks and their ordered references |
| Observability | Thread, Trace, ChannelProbe, ProviderQuotaStatus | Request grouping and provider health |
| Storage and configuration | DataStorage, System, Prompt, PromptProtectionRule | Payload storage, system settings, prompts, and prompt protection rules |
| Plugins | Plugin, PluginStorage, PluginSchedule, PluginScheduleRun, PluginTableStorage, PluginTableOperation | Plugin installations, KV storage, scheduled tasks, and plugin tables |
| Supporting access | OIDCIdentity, Invitation, APIKeyProfileTemplate, ChannelOverrideTemplate | Login identities, invitations, and reusable templates |

## Company Ownership

```mermaid
erDiagram
    Company ||--o{ User : employs
    Company ||--o{ Project : owns
    Company ||--o{ Role : defines
    Company ||--o{ Channel : owns
    Company ||--o{ Model : owns
    Company ||--o{ PromptProtectionRule : owns
    Company ||--o{ Invitation : issues
    Project o|--o{ Invitation : targets
```

## Core Relationships

```mermaid
erDiagram
    User ||--o{ UserProject : joins
    Project ||--o{ UserProject : has_members
    User ||--o{ UserRole : receives
    Role ||--o{ UserRole : assigned_through
    Project o|--o{ Role : defines
    User ||--o{ OIDCIdentity : signs_in_with

    User o|--o{ APIKey : owns
    Project ||--o{ APIKey : contains
    Project ||--o{ Prompt : contains
    Project ||--o{ APIKeyProfileTemplate : contains
    User ||--o{ ChannelOverrideTemplate : owns

    Project ||--o{ Thread : contains
    Project ||--o{ Trace : contains
    Thread o|--o{ Trace : groups
    Trace o|--o{ Request : groups
    Project ||--o{ Request : owns
    APIKey o|--o{ Request : authenticates
    Channel o|--o{ Request : routes
    DataStorage o|--o{ Request : stores

    Request ||--o{ RequestExecution : attempts
    Request ||--o{ UsageLog : accounts
    Project ||--o{ UsageLog : accounts
    Channel ||--o{ RequestExecution : executes
    Channel o|--o{ UsageLog : attributes
    DataStorage o|--o{ RequestExecution : stores

    Request o|--o{ RequestBodyChunkRef : body
    RequestExecution o|--o{ RequestBodyChunkRef : body
    RequestBodyChunk ||--o{ RequestBodyChunkRef : referenced_by

    Channel ||--o{ ChannelModelPrice : prices
    ChannelModelPrice ||--o{ ChannelModelPriceVersion : versions
    Channel ||--o{ ChannelProbe : probes
    Channel o|--o| ProviderQuotaStatus : reports
```

## Plugin Entities

Plugin tables have no Ent edges between them; they are linked by ID fields:

```mermaid
erDiagram
    Plugin ||--o{ PluginStorage : installation_id
    Plugin ||--o{ PluginSchedule : installation_id
    PluginSchedule ||--o{ PluginScheduleRun : schedule_id
    Plugin ||--o{ PluginTableStorage : plugin_id
    PluginTableStorage ||--o{ PluginTableOperation : storage_id
```

A plugin can have several table storage generations (for example during an upgrade or removal); at most one is marked current through `active_plugin_id`.

## Relationship Notes

- Every user, project, role, channel, model, prompt protection rule, and invitation belongs to one company. Project data (members, API keys, requests, traces, and so on) belongs to a company through its project; user data (OIDC identities, channel override templates, user roles) through its user; channel data (prices, probes, quota status) through its channel.
- Exactly one company is the platform company (`is_platform`). System, DataStorage, and Plugin are platform-level resources that only platform company users can access.
- Users join multiple projects within their company through `UserProject` and receive roles through `UserRole`.
- Roles can be company-level or project-scoped. Permissions combine ownership, membership, roles, and scopes.
- An invitation can target a project; an invitation without a project invites a company admin.
- Every request belongs to a project. API key, trace, channel, and data storage links may be absent depending on the request source or processing stage.
- `Request` represents the client-facing request. `RequestExecution` represents one provider attempt, so retries or failover can create multiple executions.
- Request and execution bodies can be split into content-deduplicated `RequestBodyChunk` rows, referenced in original order by `RequestBodyChunkRef`. A chunk that is still referenced must not be deleted.
- `UsageLog` stores request accounting and can attribute usage to a channel.
- `Thread` groups traces, and `Trace` groups related requests.

## Request Lifecycle

```text
API key or admin request
  -> Request
  -> one or more RequestExecution records
  -> UsageLog
```

Request and response payloads may be stored in the primary database or through `DataStorage`; the relationship model stays the same.

## Data Boundaries

- The company is the outermost isolation boundary: queries with a company context return only that company's rows, and writes check that owning foreign keys belong to the current company.
- Project-scoped data must remain scoped by project during queries and mutations.
- System, DataStorage, and Plugin are maintained by the platform company; users of other companies, including their owners, cannot read or write them.
- Entities that need historical identity or uniqueness semantics use soft deletion as configured in their Ent schemas.

## Source of Truth

This document is for domain orientation only. For exact fields, constraints, indexes, and generated database definitions, see:

- `internal/ent/schema/` for hand-written entity definitions and relationships
- `internal/ent/schema/schematype/company_scope.go` for company query filtering and write checks
- `internal/ent/migrate/schema.go` for the generated migration schema
- `internal/server/biz/` for lifecycle and business constraints

## Related Resources

- [Database Tables](database-tables.md): columns of every table, grouped by data domain
- [Transformation Flow Architecture](transformation-flow.md)
- [Fine-grained Permission Guide](../guides/permissions.md)
- [Tracing Guide](../guides/tracing.md)
