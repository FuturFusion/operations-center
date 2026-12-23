CREATE TABLE IF NOT EXISTS schema (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  version INTEGER NOT NULL,
  updated_at DATETIME NOT NULL,
  UNIQUE (version)
);

CREATE TABLE patches (
    id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
    name VARCHAR(255) NOT NULL,
    applied_at DATETIME NOT NULL,
    UNIQUE (name)
);

CREATE TABLE tokens (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  uses_remaining INTEGER NOT NULL,
  expire_at DATETIME NOT NULL,
  description TEXT NOT NULL,
  channel_id INTEGER NOT NULL DEFAULT 0,
  auto_remove BOOLEAN NOT NULL DEFAULT 0,
  UNIQUE(uuid),
  FOREIGN KEY (channel_id) REFERENCES channels(id)
);

CREATE TABLE clusters (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  name TEXT NOT NULL,
  connection_url TEXT NOT NULL,
  certificate TEXT,
  status TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  channel_id INTEGER NOT NULL DEFAULT 0,
  description TEXT NOT NULL DEFAULT '',
  properties TEXT NOT NULL DEFAULT '',
  update_status TEXT NOT NULL DEFAULT '',
  config TEXT NOT NULL DEFAULT '',
  uuid TEXT NOT NULL,
  UNIQUE (name),
  UNIQUE (certificate),
  UNIQUE (uuid),
  CHECK (name <> ''),
  CHECK (uuid <> ''),
  FOREIGN KEY (channel_id) REFERENCES channels(id)
);

CREATE TABLE servers (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  cluster_id INTEGER,
  name TEXT NOT NULL,
  type TEXT NOT NULL,
  connection_url TEXT NOT NULL,
  certificate TEXT,
  status TEXT NOT NULL,
  hardware_data TEXT NOT NULL,
  os_data TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  last_seen DATETIME NOT NULL DEFAULT '0000-01-01 00:00:00.0+00:00',
  public_connection_url TEXT NOT NULL DEFAULT '',
  version_data TEXT NOT NULL DEFAULT '',
  channel_id INTEGER NOT NULL DEFAULT 0,
  status_detail TEXT NOT NULL DEFAULT '',
  description TEXT NOT NULL DEFAULT '',
  properties TEXT NOT NULL DEFAULT '',
  last_status_updated DATETIME NOT NULL DEFAULT '0000-01-01 00:00:00.0+00:00',
  bmc_config TEXT NOT NULL DEFAULT '{}',
  registration_token TEXT,
  system_uuid TEXT,
  machine_id TEXT,
  bmc_data TEXT NOT NULL DEFAULT '{}',
  status_internal TEXT NOT NULL DEFAULT '{}',
  UNIQUE (name),
  UNIQUE (certificate),
  UNIQUE (system_uuid),
  UNIQUE (machine_id),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE,
  FOREIGN KEY (channel_id) REFERENCES channels(id),
  CHECK (name <> '')
);

CREATE TABLE updates (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  origin TEXT NOT NULL,
  "version" TEXT NOT NULL,
  published_at DATETIME NOT NULL,
  severity TEXT NOT NULL,
  upstream_channels TEXT NOT NULL,
  files TEXT NOT NULL,
  "url" NOT NULL DEFAULT '',
  "status" NOT NULL DEFAULT 'ready',
  last_updated DATETIME NOT NULL DEFAULT '0000-01-01 00:00:00.0+00:00',
  member_id INTEGER NOT NULL,
  UNIQUE(uuid),
  FOREIGN KEY (member_id) REFERENCES cluster_members (id) ON DELETE CASCADE
);

CREATE TABLE channels (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  name TEXT NOT NULL,
  description TEXT NOT NULL,
  last_updated DATETIME NOT NULL DEFAULT '0000-01-01 00:00:00.0+00:00',
  UNIQUE(name),
  CHECK (name <> '')
);

INSERT INTO channels (name, description, last_updated) VALUES ('stable', 'Stable updates channel', strftime('%Y-%m-%d %H:%M:%f+00:00'));

CREATE TABLE channels_updates (
    channel_id INTEGER NOT NULL,
    update_id INTEGER NOT NULL,
    FOREIGN KEY (channel_id) REFERENCES channels (id) ON DELETE CASCADE,
    FOREIGN KEY (update_id) REFERENCES updates (id) ON DELETE CASCADE,
    UNIQUE (channel_id, update_id)
);

CREATE TABLE images (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  project_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, project_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);

CREATE TABLE instances (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  server_id INTEGER NOT NULL,
  project_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, project_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE,
  FOREIGN KEY (server_id) REFERENCES servers(id) ON DELETE CASCADE
);

CREATE TABLE networks (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  project_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, project_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);

CREATE TABLE network_acls (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  project_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, project_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);

CREATE TABLE network_address_sets (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  project_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, project_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);

CREATE TABLE network_forwards (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  project_name TEXT NOT NULL,
  network_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, project_name, network_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);

CREATE TABLE network_integrations (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);

CREATE TABLE network_load_balancers (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  project_name TEXT NOT NULL,
  network_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, project_name, network_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);

CREATE TABLE network_peers (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  project_name TEXT NOT NULL,
  network_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, project_name,network_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);

CREATE TABLE network_zones (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  project_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, project_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);

CREATE TABLE profiles (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  project_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, project_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);

CREATE TABLE projects (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);

CREATE TABLE storage_buckets (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  server_id INTEGER,
  project_name TEXT NOT NULL,
  storage_pool_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, server_id, project_name, storage_pool_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE,
  FOREIGN KEY (server_id) REFERENCES servers(id) ON DELETE CASCADE
);

CREATE TABLE storage_pools (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);

CREATE TABLE storage_volumes (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  server_id INTEGER,
  project_name TEXT NOT NULL,
  storage_pool_name TEXT NOT NULL,
  name TEXT NOT NULL,
  type TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, server_id, project_name, storage_pool_name, name, type),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE,
  FOREIGN KEY (server_id) REFERENCES servers(id) ON DELETE CASCADE
);

CREATE TABLE tokens_seeds (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  token_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  description TEXT NOT NULL,
  public BOOLEAN NOT NULL,
  seeds TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  image_revision TEXT NOT NULL DEFAULT '',
  UNIQUE (token_id, name),
  FOREIGN KEY (token_id) REFERENCES tokens(id) ON DELETE CASCADE,
  CHECK (name <> '')
);

CREATE TABLE cluster_templates (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  name TEXT NOT NULL,
  description TEXT NOT NULL,
  service_config_template TEXT NOT NULL,
  application_config_template TEXT NOT NULL,
  variables TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (name),
  CHECK (name <> '')
);

CREATE TABLE cluster_artifacts (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  cluster_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  description TEXT NOT NULL,
  properties TEXT NOT NULL,
  files TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  member_id INTEGER NOT NULL,
  UNIQUE (cluster_id, name),
  CHECK (name <> ''),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE,
  FOREIGN KEY (member_id) REFERENCES cluster_members (id) ON DELETE CASCADE
);

CREATE TABLE warnings (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  type TEXT NOT NULL,
  scope TEXT NOT NULL,
  entity_type TEXT NOT NULL,
  entity TEXT NOT NULL,
  status TEXT NOT NULL,
  messages TEXT NOT NULL,
  count INTEGER NOT NULL,
  first_occurrence DATETIME NOT NULL,
  last_occurrence DATETIME NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (type, scope, entity_type, entity)
);

CREATE TABLE incus_image_sources (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  name TEXT NOT NULL,
  url TEXT NOT NULL,
  filter_expression TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (name),
  UNIQUE (url),
  CHECK (name <> '')
);

CREATE TABLE incus_images (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  name TEXT NOT NULL,
  description TEXT NOT NULL,
  operating_system TEXT NOT NULL,
  release TEXT NOT NULL,
  architecture TEXT NOT NULL,
  variant TEXT NOT NULL,
  versions TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  aliases TEXT NOT NULL DEFAULT '',
  incus_image_source_id INTEGER,
  member_id INTEGER NOT NULL,
  UNIQUE (operating_system, release, variant, architecture),
  FOREIGN KEY (incus_image_source_id) REFERENCES incus_image_sources(id),
  FOREIGN KEY (member_id) REFERENCES cluster_members (id) ON DELETE CASCADE,
  CHECK (name <> '')
);

CREATE TABLE IF NOT EXISTS cluster_members (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  name TEXT NOT NULL,
  description TEXT NOT NULL,
  address TEXT NOT NULL,
  schema INTEGER NOT NULL,
  heartbeat DATETIME DEFAULT CURRENT_TIMESTAMP,
  state INTEGER NOT NULL DEFAULT 0,
  certificate TEXT,
  UNIQUE (name),
  UNIQUE (address)
);

CREATE TABLE IF NOT EXISTS cluster_join_tokens (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  server_name TEXT NOT NULL,
  secret TEXT NOT NULL,
  cluster_fingerprint TEXT NOT NULL,
  cluster_addresses TEXT NOT NULL,
  expiration_date DATETIME NOT NULL,
  joiner_fingerprint TEXT NOT NULL DEFAULT '',
  UNIQUE (server_name),
  UNIQUE (secret)
);

CREATE TABLE IF NOT EXISTS config (
    id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
    node_id INTEGER,
    data TEXT NOT NULL DEFAULT '{}',
    FOREIGN KEY (node_id) REFERENCES cluster_members(id) ON DELETE CASCADE,
    UNIQUE (node_id)
);

-- UNIQUE (node_id) doesn't cover NULL, the shared config row.
CREATE UNIQUE INDEX IF NOT EXISTS config_shared ON config ((node_id IS NULL)) WHERE node_id IS NULL;

CREATE TABLE media (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  type TEXT NOT NULL,
  name TEXT NOT NULL,
  member_id INTEGER NOT NULL,
  config TEXT NOT NULL DEFAULT '{}',
  expires_at DATETIME NOT NULL,
  UNIQUE (type, name),
  FOREIGN KEY (member_id) REFERENCES cluster_members (id) ON DELETE CASCADE,
  CHECK (name <> '')
);

CREATE VIEW resources AS
    SELECT 'image' AS kind, images.id, images.uuid, clusters.name AS cluster_name, NULL AS server_name, images.project_name, NULL AS parent_name, images.name, images.object, images.last_updated
    FROM images
    INNER JOIN clusters ON images.cluster_id = clusters.id
  UNION
    SELECT 'instance' AS kind, instances.id, instances.uuid, clusters.name AS cluster_name, servers.name AS server_name, instances.project_name, NULL AS parent_name, instances.name, instances.object, instances.last_updated
    FROM instances
    INNER JOIN clusters ON instances.cluster_id = clusters.id
    LEFT JOIN servers ON instances.server_id = servers.id
  UNION
    SELECT 'network' AS kind, networks.id, networks.uuid, clusters.name AS cluster_name, NULL AS server_name, networks.project_name, NULL AS parent_name, networks.name, networks.object, networks.last_updated
    FROM networks
    INNER JOIN clusters ON networks.cluster_id = clusters.id
  UNION
    SELECT 'network_acl' AS kind, network_acls.id, network_acls.uuid, clusters.name AS cluster_name, NULL AS server_name, network_acls.project_name, NULL AS parent_name, network_acls.name, network_acls.object, network_acls.last_updated
    FROM network_acls
    INNER JOIN clusters ON network_acls.cluster_id = clusters.id
  UNION
    SELECT 'network_address_set' AS kind, network_address_sets.id, network_address_sets.uuid, clusters.name AS cluster_name, NULL AS server_name, network_address_sets.project_name, NULL AS parent_name, network_address_sets.name, network_address_sets.object, network_address_sets.last_updated
    FROM network_address_sets
    INNER JOIN clusters ON network_address_sets.cluster_id = clusters.id
  UNION
    SELECT 'network_forward' AS kind, network_forwards.id, network_forwards.uuid, clusters.name AS cluster_name, NULL AS server_name, networks.project_name, network_forwards.network_name AS parent_name, network_forwards.name, network_forwards.object, network_forwards.last_updated
    FROM network_forwards
    INNER JOIN clusters ON network_forwards.cluster_id = clusters.id
    LEFT JOIN networks ON network_forwards.network_name = networks.name
  UNION
    SELECT 'network_integration' AS kind, network_integrations.id, network_integrations.uuid, clusters.name AS cluster_name, NULL AS server_name, NULL AS project_name, NULL AS parent_name, network_integrations.name, network_integrations.object, network_integrations.last_updated
    FROM network_integrations
    INNER JOIN clusters ON network_integrations.cluster_id = clusters.id
  UNION
    SELECT 'network_load_balancer' AS kind, network_load_balancers.id, network_load_balancers.uuid, clusters.name AS cluster_name, NULL AS server_name, networks.project_name, network_load_balancers.network_name AS parent_name, network_load_balancers.name, network_load_balancers.object, network_load_balancers.last_updated
    FROM network_load_balancers
    INNER JOIN clusters ON network_load_balancers.cluster_id = clusters.id
    LEFT JOIN networks ON network_load_balancers.network_name = networks.name
  UNION
    SELECT 'network_peer' AS kind, network_peers.id, network_peers.uuid, clusters.name AS cluster_name, NULL AS server_name, networks.project_name, network_peers.network_name AS parent_name, network_peers.name, network_peers.object, network_peers.last_updated
    FROM network_peers
    INNER JOIN clusters ON network_peers.cluster_id = clusters.id
    LEFT JOIN networks ON network_peers.network_name = networks.name
  UNION
    SELECT 'network_zone' AS kind, network_zones.id, network_zones.uuid, clusters.name AS cluster_name, NULL AS server_name, network_zones.project_name, NULL AS parent_name, network_zones.name, network_zones.object, network_zones.last_updated
    FROM network_zones
    INNER JOIN clusters ON network_zones.cluster_id = clusters.id
  UNION
    SELECT 'profile' AS kind, profiles.id, profiles.uuid, clusters.name AS cluster_name, NULL AS server_name, profiles.project_name, NULL AS parent_name, profiles.name, profiles.object, profiles.last_updated
    FROM profiles
    INNER JOIN clusters ON profiles.cluster_id = clusters.id
  UNION
    SELECT 'project' AS kind, projects.id, projects.uuid, clusters.name AS cluster_name, NULL AS server_name, projects.name AS project_name, NULL AS parent_name, projects.name, projects.object, projects.last_updated
    FROM projects
    INNER JOIN clusters ON projects.cluster_id = clusters.id
  UNION
    SELECT 'storage_bucket' AS kind, storage_buckets.id, storage_buckets.uuid, clusters.name AS cluster_name, servers.name AS server_name, storage_buckets.project_name, storage_buckets.storage_pool_name AS parent_name, storage_buckets.name, storage_buckets.object, storage_buckets.last_updated
    FROM storage_buckets
    INNER JOIN clusters ON storage_buckets.cluster_id = clusters.id
    LEFT JOIN servers ON storage_buckets.server_id = servers.id
  UNION
    SELECT 'storage_pool' AS kind, storage_pools.id, storage_pools.uuid, clusters.name AS cluster_name, NULL AS server_name, NULL AS project_name, NULL AS parent_name, storage_pools.name, storage_pools.object, storage_pools.last_updated
    FROM storage_pools
    INNER JOIN clusters ON storage_pools.cluster_id = clusters.id
  UNION
    SELECT 'storage_volume' AS kind, storage_volumes.id, storage_volumes.uuid, clusters.name AS cluster_name, servers.name AS server_name, storage_volumes.project_name, storage_volumes.storage_pool_name AS parent_name, storage_volumes.type || "/" || storage_volumes.name AS name, storage_volumes.object, storage_volumes.last_updated
    FROM storage_volumes
    INNER JOIN clusters ON storage_volumes.cluster_id = clusters.id
    LEFT JOIN servers ON storage_volumes.server_id = servers.id
;

INSERT INTO schema (version, updated_at) VALUES (48, strftime("%s"));
