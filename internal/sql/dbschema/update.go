package dbschema

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"maps"
)

//go:embed schema/000001_freshschema.sql
var freshSchema string

/* Database updates are one-time actions that are needed to move an
   existing database from one version of the schema to the next.

   Those updates are applied at startup time before anything else
   is initialized. This means that they should be entirely
   self-contained and not touch anything but the database.

   Calling API functions isn't allowed as such functions may themselves
   depend on a newer DB schema and so would fail when upgrading a very old
   version.

   DO NOT USE this mechanism for one-time actions which do not involve
   changes to the database schema.

   Only append to the updates list, never remove entries and never re-order them.
*/

// SchemaVersion is the current version of the cluster database schema.
var SchemaVersion = len(updates)

func Updates() map[int]update {
	mapCopy := make(map[int]update, len(updates))
	maps.Copy(mapCopy, updates)

	return mapCopy
}

func FreshSchema() string {
	return freshSchema
}

func createMembershipTables(ctx context.Context, tx *sql.Tx, version int) error {
	stmt := `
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

CREATE TABLE IF NOT EXISTS config (
    id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
    node_id INTEGER,
    data TEXT NOT NULL DEFAULT '{}',
    FOREIGN KEY (node_id) REFERENCES cluster_members(id) ON DELETE CASCADE,
    UNIQUE (node_id)
);

-- UNIQUE (node_id) doesn't cover NULL, the shared config row.
CREATE UNIQUE INDEX IF NOT EXISTS config_shared ON config ((node_id IS NULL)) WHERE node_id IS NULL;
`
	_, err := tx.ExecContext(ctx, stmt)
	if err != nil {
		return MapDBError(err)
	}

	// Only an empty database gets the standalone member, so a removed first member stays removed.
	var members int
	err = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM cluster_members`).Scan(&members)
	if err != nil {
		return MapDBError(err)
	}

	if members > 0 {
		return nil
	}

	_, err = tx.ExecContext(ctx, `INSERT INTO cluster_members (id, name, address, schema, description) VALUES (1, 'none', '0.0.0.0', ?, '')`, version)
	return MapDBError(err)
}

var updates = map[int]update{
	1:  updateFromV0,
	2:  updateFromV1,
	3:  updateFromV2,
	4:  updateFromV3,
	5:  updateFromV4,
	6:  updateFromV5,
	7:  updateFromV6,
	8:  updateFromV7,
	9:  updateFromV8,
	10: updateFromV9,
	11: updateFromV10,
	12: updateFromV11,
	13: updateFromV12,
	14: updateFromV13,
	15: updateFromV14,
	16: updateFromV15,
	17: updateFromV16,
	18: updateFromV17,
	19: updateFromV18,
	20: updateFromV19,
	21: updateFromV20,
	22: updateFromV21,
	23: updateFromV22,
	24: updateFromV23,
	25: updateFromV24,
	26: updateFromV25,
	27: updateFromV26,
	28: updateFromV27,
	29: updateFromV28,
	30: updateFromV29,
	31: updateFromV30,
	32: updateFromV31,
	33: updateFromV32,
	34: updateFromV33,
	35: updateFromV34,
	36: updateFromV35,
	37: updateFromV36,
	38: updateFromV37,
	39: updateFromV38,
	40: updateFromV39,
	41: updateFromV40,
	42: updateFromV41,
	43: updateFromV42,
	44: updateFromV43,
	45: updateFromV44,
	46: updateFromV45,
	47: updateFromV46,
	48: updateFromV47,
	49: updateFromV48,
}

func updateFromV48(ctx context.Context, tx *sql.Tx) error {
	// v48..v49 take the project of network forwards, load balancers and peers in the resources view from their own table.
	_, err := tx.ExecContext(ctx, withResourcesView(``))
	return MapDBError(err)
}

func updateFromV47(ctx context.Context, tx *sql.Tx) error {
	// v47..v48 add network address sets to the resources view.
	_, err := tx.ExecContext(ctx, withResourcesViewPreV49(``))
	return MapDBError(err)
}

func updateFromV46(ctx context.Context, tx *sql.Tx) error {
	// v46..v47 store the American spelling of the canceled deployment values.
	_, err := tx.ExecContext(ctx, `
UPDATE servers SET status_detail = 'deployment canceled' WHERE status_detail = 'deployment cancelled';
UPDATE servers SET status_detail = 'canceling' WHERE status_detail = 'cancelling';
UPDATE servers SET status_internal = json_set(status_internal, '$.deployment.state', 'canceled')
  WHERE json_extract(status_internal, '$.deployment.state') = 'cancelled';
`)
	return MapDBError(err)
}

func updateFromV45(ctx context.Context, tx *sql.Tx) error {
	// v45..v46 add tokens_seeds.image_revision.
	// Existing rows get a random revision. Then no image stored before the update matches a request anymore.
	_, err := tx.ExecContext(ctx, `
ALTER TABLE tokens_seeds ADD COLUMN image_revision TEXT NOT NULL DEFAULT '';

UPDATE tokens_seeds SET image_revision =
  lower(hex(randomblob(4)) || '-' || hex(randomblob(2)) || '-4' || substr(hex(randomblob(2)), 2) || '-' || substr('89ab', abs(random()) % 4 + 1, 1) || substr(hex(randomblob(2)), 2) || '-' || hex(randomblob(6)));
`)
	return MapDBError(err)
}

func updateFromV44(ctx context.Context, tx *sql.Tx) error {
	// v44..v45 add the join tokens of new cluster members, the member storing the files of updates, images, cluster artifacts and generated media, and the uuid of clusters.
	_, err := tx.ExecContext(ctx, withResourcesViewPreV48(`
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

ALTER TABLE updates ADD COLUMN member_id INTEGER NOT NULL DEFAULT 1 REFERENCES cluster_members (id) ON DELETE CASCADE;
ALTER TABLE incus_images ADD COLUMN member_id INTEGER NOT NULL DEFAULT 1 REFERENCES cluster_members (id) ON DELETE CASCADE;
ALTER TABLE cluster_artifacts ADD COLUMN member_id INTEGER NOT NULL DEFAULT 1 REFERENCES cluster_members (id) ON DELETE CASCADE;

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

CREATE TABLE clusters_new (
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

INSERT INTO clusters_new SELECT id, name, connection_url, certificate, status, last_updated, channel_id, description, properties, update_status, config,
  lower(hex(randomblob(4)) || '-' || hex(randomblob(2)) || '-4' || substr(hex(randomblob(2)), 2) || '-' || substr('89ab', abs(random()) % 4 + 1, 1) || substr(hex(randomblob(2)), 2) || '-' || hex(randomblob(6)))
  FROM clusters;
DROP TABLE clusters;
ALTER TABLE clusters_new RENAME TO clusters;
`))
	return MapDBError(err)
}

func updateFromV43(ctx context.Context, tx *sql.Tx) error {
	// v43..v44 add the member table of the database and the shared config.
	return createMembershipTables(ctx, tx, 44)
}

func updateFromV42(ctx context.Context, tx *sql.Tx) error {
	// v42..v43 add uuid to the resources view.
	stmt := withResourcesViewPreV48(``)
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV41(ctx context.Context, tx *sql.Tx) error {
	// v41..v42 normalize servers.system_uuid and servers.machine_id to lower case.
	// Clear the identifier on all but the oldest row of a case insensitive
	// duplicate group, since lower casing would otherwise violate the UNIQUE
	// constraints. This is a precaution for an extremely unlikely case, since
	// this would be a UUID clash.
	stmt := `
UPDATE servers SET system_uuid = NULL
  WHERE system_uuid IS NOT NULL
    AND id NOT IN (SELECT MIN(id) FROM servers WHERE system_uuid IS NOT NULL GROUP BY lower(system_uuid));

UPDATE servers SET machine_id = NULL
  WHERE machine_id IS NOT NULL
    AND id NOT IN (SELECT MIN(id) FROM servers WHERE machine_id IS NOT NULL GROUP BY lower(machine_id));

UPDATE servers SET system_uuid = lower(system_uuid) WHERE system_uuid IS NOT NULL;
UPDATE servers SET machine_id = lower(machine_id) WHERE machine_id IS NOT NULL;
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV40(ctx context.Context, tx *sql.Tx) error {
	// v40..v41 allow NULL for servers.certificate to make the absence of a
	// certificate not breaking the UNIQUE constraint.
	stmt := withResourcesViewPreV43(`
CREATE TABLE servers_new (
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

INSERT INTO servers_new
  SELECT id, cluster_id, name, type, connection_url,
  CASE WHEN certificate == '' THEN NULL ELSE certificate END,
  status, hardware_data, os_data, last_updated, last_seen, public_connection_url,
  version_data, channel_id, status_detail, description, properties,
  last_status_updated, bmc_config, registration_token, system_uuid, machine_id,
  bmc_data, status_internal
  FROM servers;
DROP TABLE servers;
ALTER TABLE servers_new RENAME TO servers;
`)

	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV39(ctx context.Context, tx *sql.Tx) error {
	// v39..v40 add servers.status_internal column.
	stmt := `
	ALTER TABLE servers ADD COLUMN status_internal TEXT NOT NULL DEFAULT '{}';
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV38(ctx context.Context, tx *sql.Tx) error {
	// v38..v39 add servers.bmc_data column.
	stmt := `
	ALTER TABLE servers ADD COLUMN bmc_data TEXT NOT NULL DEFAULT '{}';
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV37(ctx context.Context, tx *sql.Tx) error {
	// v37..v38 add BMC related fields to servers table.
	stmt := withResourcesViewPreV43(`
CREATE TABLE servers_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  cluster_id INTEGER,
  name TEXT NOT NULL,
  type TEXT NOT NULL,
  connection_url TEXT NOT NULL,
  certificate TEXT NOT NULL,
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
  UNIQUE (name),
  UNIQUE (certificate),
  UNIQUE (system_uuid),
  UNIQUE (machine_id),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE,
  FOREIGN KEY (channel_id) REFERENCES channels(id),
  CHECK (name <> '')
);

INSERT INTO servers_new
  SELECT id, cluster_id, name, type, connection_url, certificate, status, hardware_data, os_data, last_updated,
  last_seen, public_connection_url, version_data, channel_id, status_detail, description, properties,
  last_status_updated, '{}', null, null, null
  FROM servers;
DROP TABLE servers;
ALTER TABLE servers_new RENAME TO servers;
`)
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV36(ctx context.Context, tx *sql.Tx) error {
	// v36..v37 add image_sources table and add foreign key from incus_images to image_sources.
	stmt := `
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

CREATE TABLE incus_images_new (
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
  UNIQUE (operating_system, release, variant, architecture),
  FOREIGN KEY (incus_image_source_id) REFERENCES incus_image_sources(id),
  CHECK (name <> '')
);

INSERT INTO incus_images_new SELECT id, name, description, operating_system, release, architecture, variant, versions, last_updated, aliases, NULL FROM incus_images;
DROP TABLE incus_images;
ALTER TABLE incus_images_new RENAME TO incus_images;
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV35(ctx context.Context, tx *sql.Tx) error {
	// v35..v36 add incus_images.aliases column.
	stmt := `
	ALTER TABLE incus_images ADD COLUMN aliases TEXT NOT NULL DEFAULT '';
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV34(ctx context.Context, tx *sql.Tx) error {
	// v34..v35 add incus_images table.
	stmt := `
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
  UNIQUE (operating_system, release, variant, architecture)
);
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV33(ctx context.Context, tx *sql.Tx) error {
	// v33..v34 add warnings table.
	stmt := `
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
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV32(ctx context.Context, tx *sql.Tx) error {
	// v32..v33 add field last_status_updated to servers table.
	stmt := `
ALTER TABLE servers ADD COLUMN last_status_updated DATETIME NOT NULL DEFAULT '0000-01-01 00:00:00.0+00:00';
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV31(ctx context.Context, tx *sql.Tx) error {
	// v31..v32 convert clusters.config.rolling_restart.post_restore_delay duration value from int to string.
	// Compensate for UI bug where the value was micro seconds and not nano seconds.
	stmt := `
UPDATE clusters SET config = json_set(
	config,
	'$.rolling_restart.post_restore_delay',
	CASE ( json_extract(config, '$.rolling_restart.post_restore_delay') / 1000000000) < 1
		WHEN true THEN ( json_extract(config, '$.rolling_restart.post_restore_delay') / 1000000) || 's'
		ELSE ( json_extract(config, '$.rolling_restart.post_restore_delay') / 1000000000) || 's'
	END
)
WHERE json_extract(config, '$.rolling_restart.post_restore_delay') IS NOT NULL;
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV30(ctx context.Context, tx *sql.Tx) error {
	// v30..v31 remove updates.changelog property
	stmt := `
ALTER TABLE updates DROP COLUMN changelog;
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV29(ctx context.Context, tx *sql.Tx) error {
	// v29..v30 add cluster update status
	stmt := `
ALTER TABLE clusters ADD COLUMN update_status TEXT NOT NULL DEFAULT '';
ALTER TABLE clusters ADD COLUMN config TEXT NOT NULL DEFAULT '';
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV28(ctx context.Context, tx *sql.Tx) error {
	// v28..v29 add description and custom properties to clusters and servers
	stmt := `
ALTER TABLE clusters ADD COLUMN description TEXT NOT NULL DEFAULT '';
ALTER TABLE clusters ADD COLUMN properties TEXT NOT NULL DEFAULT '';

ALTER TABLE servers ADD COLUMN description TEXT NOT NULL DEFAULT '';
ALTER TABLE servers ADD COLUMN properties TEXT NOT NULL DEFAULT '';
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV27(ctx context.Context, tx *sql.Tx) error {
	// v27..v28 add servers.status_detail
	stmt := `
ALTER TABLE servers ADD COLUMN status_detail TEXT NOT NULL DEFAULT '';

UPDATE servers
SET version_data = json_set(
    version_data,
    '$.applications',
    (
        SELECT json_group_array(
            json_set(
                value,
                '$.in_maintenance',
                CASE json_extract(value, '$.in_maintenance')
                    WHEN 1 THEN 2
                    WHEN 0 THEN 0
                END
            )
        )
        FROM json_each(version_data, '$.applications')
    )
);
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV26(ctx context.Context, tx *sql.Tx) error {
	// v26..v27 add tokens.auto_remove
	stmt := `
ALTER TABLE tokens ADD COLUMN auto_remove BOOLEAN NOT NULL DEFAULT 0;
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV25(ctx context.Context, tx *sql.Tx) error {
	// v25..v26 add project column for inventory entities, where project is derived from their parent
	stmt := withResourcesViewPreV43(`
-- Drop existing inventory tables, the data will be fetched by Operations Center upon start
-- anyway and there is no way to fill the added project_name column with the correct value.
DROP TABLE network_forwards;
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

DROP TABLE network_load_balancers;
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

DROP TABLE network_peers;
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
`)
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV24(ctx context.Context, tx *sql.Tx) error {
	// v24..v25 add channel_id foreign key to tokens
	stmt := `
CREATE TABLE tokens_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  uses_remaining INTEGER NOT NULL,
  expire_at DATETIME NOT NULL,
  description TEXT NOT NULL,
  channel_id INTEGER NOT NULL DEFAULT 0,
  UNIQUE(uuid),
  FOREIGN KEY (channel_id) REFERENCES channels(id)
);
WITH stable_channel AS (
  -- Find the id for the channel 'stable', if not found, fall back to the channel with the lowest id.
  SELECT id FROM (SELECT id, 1 AS prio FROM channels WHERE name = 'stable' UNION SELECT * FROM (SELECT id, 2 AS prio FROM channels ORDER BY id LIMIT 1)) ORDER BY prio LIMIT 1
)
INSERT INTO tokens_new SELECT id, uuid, uses_remaining, expire_at, description, (SELECT id FROM stable_channel) FROM tokens;
DROP TABLE tokens;
ALTER TABLE tokens_new RENAME TO tokens;
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV23(ctx context.Context, tx *sql.Tx) error {
	// v23..v24 add channel_id foreign key to servers and clusters
	stmt := withResourcesViewPreV43(`
CREATE TABLE servers_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  cluster_id INTEGER,
  name TEXT NOT NULL,
  type TEXT NOT NULL,
  connection_url TEXT NOT NULL,
  certificate TEXT NOT NULL,
  status TEXT NOT NULL,
  hardware_data TEXT NOT NULL,
  os_data TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  last_seen DATETIME NOT NULL DEFAULT '0000-01-01 00:00:00.0+00:00',
  public_connection_url TEXT NOT NULL DEFAULT '',
  version_data TEXT NOT NULL DEFAULT '',
  channel_id INTEGER NOT NULL DEFAULT 0,
  UNIQUE (name),
  UNIQUE (certificate),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE,
  FOREIGN KEY (channel_id) REFERENCES channels(id),
  CHECK (name <> '')
);
WITH stable_channel AS (
  -- Find the id for the channel 'stable', if not found, fall back to the channel with the lowest id.
  SELECT id FROM (SELECT id, 1 AS prio FROM channels WHERE name = 'stable' UNION SELECT * FROM (SELECT id, 2 AS prio FROM channels ORDER BY id LIMIT 1)) ORDER BY prio LIMIT 1
)
INSERT INTO servers_new SELECT id, cluster_id, name, type, connection_url, certificate, status, hardware_data, os_data, last_updated, last_seen, public_connection_url, version_data, (SELECT id FROM stable_channel) FROM servers;
DROP TABLE servers;
ALTER TABLE servers_new RENAME TO servers;

CREATE TABLE clusters_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  name TEXT NOT NULL,
  connection_url TEXT NOT NULL,
  certificate TEXT,
  status TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  channel_id INTEGER NOT NULL DEFAULT 0,
  UNIQUE (name),
  UNIQUE (certificate),
  CHECK (name <> ''),
  FOREIGN KEY (channel_id) REFERENCES channels(id)
);
WITH stable_channel AS (
  -- Find the id for the channel 'stable', if not found, fall back to the channel with the lowest id.
  SELECT id FROM (SELECT id, 1 AS prio FROM channels WHERE name = 'stable' UNION SELECT * FROM (SELECT id, 2 AS prio FROM channels ORDER BY id LIMIT 1)) ORDER BY prio LIMIT 1
)
INSERT INTO clusters_new SELECT id, name, connection_url, certificate, status, last_updated, (SELECT id FROM stable_channel) FROM clusters;
DROP TABLE clusters;
ALTER TABLE clusters_new RENAME TO clusters;
`)
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV22(ctx context.Context, tx *sql.Tx) error {
	// v22..v23 add update_channels
	stmt := `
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

WITH stable_channel AS (
  SELECT id FROM channels WHERE name = 'stable'
)
INSERT INTO channels_updates
SELECT (SELECT id FROM stable_channel), id FROM updates;
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV21(ctx context.Context, tx *sql.Tx) error {
	// v21..v22 add table to keep track on the applied patches
	stmt := `
CREATE TABLE patches (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  name VARCHAR(255) NOT NULL,
  applied_at DATETIME NOT NULL,
  UNIQUE (name)
);
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV20(ctx context.Context, tx *sql.Tx) error {
	// v20..v21 rename channels to upstream_channels
	stmt := `
ALTER TABLE updates RENAME COLUMN channels TO upstream_channels;
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV19(ctx context.Context, tx *sql.Tx) error {
	// v19..v20 add version_data to servers table
	stmt := `
ALTER TABLE servers ADD COLUMN version_data TEXT NOT NULL DEFAULT '';
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV18(ctx context.Context, tx *sql.Tx) error {
	// v18..v19 make server relation for storage buckets optional
	stmt := withResourcesViewPreV43(`
CREATE TABLE storage_buckets_new (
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
INSERT INTO storage_buckets_new SELECT id, uuid, cluster_id, server_id, project_name, storage_pool_name, name, object, last_updated FROM storage_buckets;
DROP TABLE storage_buckets;
ALTER TABLE storage_buckets_new RENAME TO storage_buckets;
`)
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV17(ctx context.Context, tx *sql.Tx) error {
	// v17..v18 allow NULL for clusters.certificate to make the absence of a
	// certificate not breaking the UNIQUE constraint:
	// https://www.sqlite.org/lang_createindex.html#unique_indexes
	// Replace all empty string certificates with NULL.
	stmt := withResourcesViewPreV43(`
CREATE TABLE clusters_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  name TEXT NOT NULL,
  connection_url TEXT NOT NULL,
  certificate TEXT,
  status TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (name),
  UNIQUE (certificate),
  CHECK (name <> '')
);
INSERT INTO clusters_new SELECT id, name, connection_url, CASE WHEN certificate == '' THEN NULL ELSE certificate END, status, last_updated FROM clusters;
DROP TABLE clusters;
ALTER TABLE clusters_new RENAME TO clusters;
`)
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV16(ctx context.Context, tx *sql.Tx) error {
	// v16..v17 add table cluster_artifacts
	stmt := `
CREATE TABLE cluster_artifacts (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  cluster_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  description TEXT NOT NULL,
  properties TEXT NOT NULL,
  files TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (cluster_id, name),
  CHECK (name <> ''),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV15(ctx context.Context, tx *sql.Tx) error {
	// v15..v16 remove server_id from unique key constraint on instances
	stmt := withResourcesViewPreV43(`
CREATE TABLE instances_new (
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
INSERT INTO instances_new SELECT id, uuid, cluster_id, server_id, project_name, name, object, last_updated FROM instances;
DROP TABLE instances;
ALTER TABLE instances_new RENAME TO instances;
`)
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV14(ctx context.Context, tx *sql.Tx) error {
	// v14..v15 add table cluster_templates
	stmt := `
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
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV13(ctx context.Context, tx *sql.Tx) error {
	// v13..v14 add check constraint on name for servers and clusters
	stmt := withResourcesViewPreV43(`
CREATE TABLE servers_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  cluster_id INTEGER,
  name TEXT NOT NULL,
  type TEXT NOT NULL,
  connection_url TEXT NOT NULL,
  certificate TEXT NOT NULL,
  status TEXT NOT NULL,
  hardware_data TEXT NOT NULL,
  os_data TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  last_seen DATETIME NOT NULL DEFAULT '0000-01-01 00:00:00.0+00:00',
  public_connection_url TEXT NOT NULL DEFAULT '',
  UNIQUE (name),
  UNIQUE (certificate),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE,
  CHECK (name <> '')
);
INSERT INTO servers_new SELECT id, cluster_id, name, type, connection_url, certificate, status, hardware_data, os_data, last_updated, last_seen, public_connection_url FROM servers;
DROP TABLE servers;
ALTER TABLE servers_new RENAME TO servers;

CREATE TABLE clusters_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  name TEXT NOT NULL,
  connection_url TEXT NOT NULL,
  certificate TEXT NOT NULL,
  status TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (name),
  UNIQUE (certificate),
  CHECK (name <> '')
);
INSERT INTO clusters_new SELECT id, name, connection_url, certificate, status, last_updated FROM clusters;
DROP TABLE clusters;
ALTER TABLE clusters_new RENAME TO clusters;
`)
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV12(ctx context.Context, tx *sql.Tx) error {
	// v12..v13 add column public_connection_url in servers
	stmt := `
ALTER TABLE servers ADD COLUMN public_connection_url TEXT NOT NULL DEFAULT '';
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV11(ctx context.Context, tx *sql.Tx) error {
	// v11..v12 add table token_seed_config
	stmt := `
CREATE TABLE tokens_seeds (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  token_id INTEGER NOT NULL,
  name TEXT NOT NULL,
  description TEXT NOT NULL,
  public BOOLEAN NOT NULL,
  seeds TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (token_id, name),
  FOREIGN KEY (token_id) REFERENCES tokens(id) ON DELETE CASCADE,
  CHECK (name <> '')
);
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV10(ctx context.Context, tx *sql.Tx) error {
	// v10..v11 rename column channel to channels in updates
	stmt := `
ALTER TABLE updates RENAME COLUMN channel TO channels;
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV9(ctx context.Context, tx *sql.Tx) error {
	// v9..v10 remove column external_id from updates
	stmt := `
ALTER TABLE updates DROP COLUMN external_id;
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV8(ctx context.Context, tx *sql.Tx) error {
	// v8..v9 add column last_updated to updates
	stmt := `
ALTER TABLE updates ADD COLUMN last_updated DATETIME NOT NULL DEFAULT '0000-01-01 00:00:00.0+00:00';
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV7(ctx context.Context, tx *sql.Tx) error {
	// v7..v8 add column status to updates
	stmt := `
ALTER TABLE updates ADD COLUMN "status" NOT NULL DEFAULT 'ready';
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV6(ctx context.Context, tx *sql.Tx) error {
	// v6..v7 add `DELETE CASCADE` to foreign keys
	stmt := withResourcesViewPreV43(`
CREATE TABLE servers_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  cluster_id INTEGER,
  name TEXT NOT NULL,
  type TEXT NOT NULL,
  connection_url TEXT NOT NULL,
  certificate TEXT NOT NULL,
  status TEXT NOT NULL,
  hardware_data TEXT NOT NULL,
  os_data TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  last_seen DATETIME NOT NULL DEFAULT '0000-01-01 00:00:00.0+00:00',
  UNIQUE (name),
  UNIQUE (certificate),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);
INSERT INTO servers_new SELECT id, cluster_id, name, type, connection_url, certificate, status, hardware_data, os_data, last_updated, last_seen FROM servers;
DROP TABLE servers;
ALTER TABLE servers_new RENAME TO servers;

CREATE TABLE images_new (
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
INSERT INTO images_new SELECT id, uuid, cluster_id, project_name, name, object, last_updated FROM images;
DROP TABLE images;
ALTER TABLE images_new RENAME TO images;

CREATE TABLE instances_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  server_id INTEGER NOT NULL,
  project_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, server_id, project_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE,
  FOREIGN KEY (server_id) REFERENCES servers(id) ON DELETE CASCADE
);
INSERT INTO instances_new SELECT id, uuid, cluster_id, server_id, project_name, name, object, last_updated FROM instances;
DROP TABLE instances;
ALTER TABLE instances_new RENAME TO instances;

CREATE TABLE networks_new (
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
INSERT INTO networks_new SELECT id, uuid, cluster_id, project_name, name, object, last_updated FROM networks;
DROP TABLE networks;
ALTER TABLE networks_new RENAME TO networks;

CREATE TABLE network_acls_new (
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
INSERT INTO network_acls_new SELECT id, uuid, cluster_id, project_name, name, object, last_updated FROM network_acls;
DROP TABLE network_acls;
ALTER TABLE network_acls_new RENAME TO network_acls;

CREATE TABLE network_address_sets_new (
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
INSERT INTO network_address_sets_new SELECT id, uuid, cluster_id, project_name, name, object, last_updated FROM network_address_sets;
DROP TABLE network_address_sets;
ALTER TABLE network_address_sets_new RENAME TO network_address_sets;

CREATE TABLE network_forwards_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  network_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, network_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);
INSERT INTO network_forwards_new SELECT id, uuid, cluster_id, network_name, name, object, last_updated FROM network_forwards;
DROP TABLE network_forwards;
ALTER TABLE network_forwards_new RENAME TO network_forwards;

CREATE TABLE network_integrations_new (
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
INSERT INTO network_integrations_new SELECT id, uuid, cluster_id, name, object, last_updated FROM network_integrations;
DROP TABLE network_integrations;
ALTER TABLE network_integrations_new RENAME TO network_integrations;

CREATE TABLE network_load_balancers_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  network_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, network_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);
INSERT INTO network_load_balancers_new SELECT id, uuid, cluster_id, network_name, name, object, last_updated FROM network_load_balancers;
DROP TABLE network_load_balancers;
ALTER TABLE network_load_balancers_new RENAME TO network_load_balancers;

CREATE TABLE network_peers_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  network_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, network_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id) ON DELETE CASCADE
);
INSERT INTO network_peers_new SELECT id, uuid, cluster_id, network_name, name, object, last_updated FROM network_peers;
DROP TABLE network_peers;
ALTER TABLE network_peers_new RENAME TO network_peers;

CREATE TABLE network_zones_new (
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
INSERT INTO network_zones_new SELECT id, uuid, cluster_id, project_name, name, object, last_updated FROM network_zones;
DROP TABLE network_zones;
ALTER TABLE network_zones_new RENAME TO network_zones;

CREATE TABLE profiles_new (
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
INSERT INTO profiles_new SELECT id, uuid, cluster_id, project_name, name, object, last_updated FROM profiles;
DROP TABLE profiles;
ALTER TABLE profiles_new RENAME TO profiles;

CREATE TABLE projects_new (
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
INSERT INTO projects_new SELECT id, uuid, cluster_id, name, object, last_updated FROM projects;
DROP TABLE projects;
ALTER TABLE projects_new RENAME TO projects;

CREATE TABLE storage_buckets_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  server_id INTEGER NOT NULL,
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
INSERT INTO storage_buckets_new SELECT id, uuid, cluster_id, server_id, project_name, storage_pool_name, name, object, last_updated FROM storage_buckets;
DROP TABLE storage_buckets;
ALTER TABLE storage_buckets_new RENAME TO storage_buckets;

CREATE TABLE storage_pools_new (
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
INSERT INTO storage_pools_new SELECT id, uuid, cluster_id, name, object, last_updated FROM storage_pools;
DROP TABLE storage_pools;
ALTER TABLE storage_pools_new RENAME TO storage_pools;

CREATE TABLE storage_volumes_new (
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
INSERT INTO storage_volumes_new SELECT id, uuid, cluster_id, server_id, project_name, storage_pool_name, name, type, object, last_updated FROM storage_volumes;
DROP TABLE storage_volumes;
ALTER TABLE storage_volumes_new RENAME TO storage_volumes;
`)
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV5(ctx context.Context, tx *sql.Tx) error {
	// v5..v6 add column url to updates
	stmt := `
ALTER TABLE updates ADD COLUMN "url" NOT NULL DEFAULT '';
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV4(ctx context.Context, tx *sql.Tx) error {
	// v4..v5 remove column cluster_certificate from servers
	stmt := `
ALTER TABLE servers DROP COLUMN cluster_certificate;
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV3(ctx context.Context, tx *sql.Tx) error {
	// v3..v4 add column last_seen for servers
	stmt := `
ALTER TABLE servers ADD COLUMN last_seen DATETIME NOT NULL DEFAULT '0000-01-01 00:00:00.0+00:00';
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV2(ctx context.Context, tx *sql.Tx) error {
	// v2..v3 add columns certificate and status for clusters; add column cluster_certificate for servers
	stmt := withResourcesViewPreV43(`
CREATE TABLE clusters_new (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  name TEXT NOT NULL,
  connection_url TEXT NOT NULL,
  certificate TEXT NOT NULL,
  status TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (name),
  UNIQUE (certificate)
);

-- Use id as text for the certificate, since we do not have a valid certificate anyway
-- and id is unique, so the DB migration will not be blocked by a failing constraint.
INSERT INTO clusters_new SELECT id, name, connection_url, cast(id as text), 'ready', last_updated FROM clusters;

DROP TABLE clusters;

ALTER TABLE clusters_new RENAME TO clusters;

ALTER TABLE servers ADD COLUMN cluster_certificate TEXT NOT NULL DEFAULT '';
`)
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV1(ctx context.Context, tx *sql.Tx) error {
	// v1..v2 add initial operations center schema
	stmt := `
CREATE TABLE tokens (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  uses_remaining INTEGER NOT NULL,
  expire_at DATETIME NOT NULL,
  description TEXT NOT NULL,
  UNIQUE(uuid)
);

CREATE TABLE clusters (
  id INTEGER PRIMARY KEY NOT NULL,
  name TEXT NOT NULL,
  connection_url TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (name)
);

CREATE TABLE servers (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  cluster_id INTEGER,
  name TEXT NOT NULL,
  type TEXT NOT NULL,
  connection_url TEXT NOT NULL,
  certificate TEXT NOT NULL,
  status TEXT NOT NULL,
  hardware_data TEXT NOT NULL,
  os_data TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (name),
  UNIQUE (certificate),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id)
);

CREATE TABLE updates (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  origin TEXT NOT NULL,
  external_id TEXT NOT NULL,
  "version" TEXT NOT NULL,
  published_at DATETIME NOT NULL,
  severity TEXT NOT NULL,
  channel TEXT NOT NULL,
  changelog TEXT NOT NULL,
  files TEXT NOT NULL,
  UNIQUE(uuid)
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
  FOREIGN KEY (cluster_id) REFERENCES clusters(id)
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
  UNIQUE (cluster_id, server_id, project_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id),
  FOREIGN KEY (server_id) REFERENCES servers(id)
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
  FOREIGN KEY (cluster_id) REFERENCES clusters(id)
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
  FOREIGN KEY (cluster_id) REFERENCES clusters(id)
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
  FOREIGN KEY (cluster_id) REFERENCES clusters(id)
);

CREATE TABLE network_forwards (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  network_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, network_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id)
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
  FOREIGN KEY (cluster_id) REFERENCES clusters(id)
);

CREATE TABLE network_load_balancers (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  network_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, network_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id)
);

CREATE TABLE network_peers (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  network_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, network_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id)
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
  FOREIGN KEY (cluster_id) REFERENCES clusters(id)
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
  FOREIGN KEY (cluster_id) REFERENCES clusters(id)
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
  FOREIGN KEY (cluster_id) REFERENCES clusters(id)
);

CREATE TABLE storage_buckets (
  id INTEGER PRIMARY KEY AUTOINCREMENT NOT NULL,
  uuid TEXT NOT NULL,
  cluster_id INTEGER NOT NULL,
  server_id INTEGER NOT NULL,
  project_name TEXT NOT NULL,
  storage_pool_name TEXT NOT NULL,
  name TEXT NOT NULL,
  object TEXT NOT NULL,
  last_updated DATETIME NOT NULL,
  UNIQUE (uuid),
  UNIQUE (cluster_id, server_id, project_name, storage_pool_name, name),
  FOREIGN KEY (cluster_id) REFERENCES clusters(id),
  FOREIGN KEY (server_id) REFERENCES servers(id)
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
  FOREIGN KEY (cluster_id) REFERENCES clusters(id)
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
  FOREIGN KEY (cluster_id) REFERENCES clusters(id),
  FOREIGN KEY (server_id) REFERENCES servers(id)
);

CREATE VIEW resources AS
    SELECT 'image' AS kind, images.id, clusters.name AS cluster_name, NULL AS server_name, images.project_name, NULL AS parent_name, images.name, images.object, images.last_updated
    FROM images
    INNER JOIN clusters ON images.cluster_id = clusters.id
  UNION
    SELECT 'instance' AS kind, instances.id, clusters.name AS cluster_name, servers.name AS server_name, instances.project_name, NULL AS parent_name, instances.name, instances.object, instances.last_updated
    FROM instances
    INNER JOIN clusters ON instances.cluster_id = clusters.id
    LEFT JOIN servers ON instances.server_id = servers.id
  UNION
    SELECT 'network' AS kind, networks.id, clusters.name AS cluster_name, NULL AS server_name, networks.project_name, NULL AS parent_name, networks.name, networks.object, networks.last_updated
    FROM networks
    INNER JOIN clusters ON networks.cluster_id = clusters.id
  UNION
    SELECT 'network_acl' AS kind, network_acls.id, clusters.name AS cluster_name, NULL AS server_name, network_acls.project_name, NULL AS parent_name, network_acls.name, network_acls.object, network_acls.last_updated
    FROM network_acls
    INNER JOIN clusters ON network_acls.cluster_id = clusters.id
  UNION
    SELECT 'network_forward' AS kind, network_forwards.id, clusters.name AS cluster_name, NULL AS server_name, networks.project_name, network_forwards.network_name AS parent_name, network_forwards.name, network_forwards.object, network_forwards.last_updated
    FROM network_forwards
    INNER JOIN clusters ON network_forwards.cluster_id = clusters.id
    LEFT JOIN networks ON network_forwards.network_name = networks.name
  UNION
    SELECT 'network_integration' AS kind, network_integrations.id, clusters.name AS cluster_name, NULL AS server_name, NULL AS project_name, NULL AS parent_name, network_integrations.name, network_integrations.object, network_integrations.last_updated
    FROM network_integrations
    INNER JOIN clusters ON network_integrations.cluster_id = clusters.id
  UNION
    SELECT 'network_load_balancer' AS kind, network_load_balancers.id, clusters.name AS cluster_name, NULL AS server_name, networks.project_name, network_load_balancers.network_name AS parent_name, network_load_balancers.name, network_load_balancers.object, network_load_balancers.last_updated
    FROM network_load_balancers
    INNER JOIN clusters ON network_load_balancers.cluster_id = clusters.id
    LEFT JOIN networks ON network_load_balancers.network_name = networks.name
  UNION
    SELECT 'network_peer' AS kind, network_peers.id, clusters.name AS cluster_name, NULL AS server_name, networks.project_name, network_peers.network_name AS parent_name, network_peers.name, network_peers.object, network_peers.last_updated
    FROM network_peers
    INNER JOIN clusters ON network_peers.cluster_id = clusters.id
    LEFT JOIN networks ON network_peers.network_name = networks.name
  UNION
    SELECT 'network_zone' AS kind, network_zones.id, clusters.name AS cluster_name, NULL AS server_name, network_zones.project_name, NULL AS parent_name, network_zones.name, network_zones.object, network_zones.last_updated
    FROM network_zones
    INNER JOIN clusters ON network_zones.cluster_id = clusters.id
  UNION
    SELECT 'profile' AS kind, profiles.id, clusters.name AS cluster_name, NULL AS server_name, profiles.project_name, NULL AS parent_name, profiles.name, profiles.object, profiles.last_updated
    FROM profiles
    INNER JOIN clusters ON profiles.cluster_id = clusters.id
  UNION
    SELECT 'project' AS kind, projects.id, clusters.name AS cluster_name, NULL AS server_name, projects.name AS project_name, NULL AS parent_name, projects.name, projects.object, projects.last_updated
    FROM projects
    INNER JOIN clusters ON projects.cluster_id = clusters.id
  UNION
    SELECT 'storage_bucket' AS kind, storage_buckets.id, clusters.name AS cluster_name, servers.name AS server_name, storage_buckets.project_name, storage_buckets.storage_pool_name AS parent_name, storage_buckets.name, storage_buckets.object, storage_buckets.last_updated
    FROM storage_buckets
    INNER JOIN clusters ON storage_buckets.cluster_id = clusters.id
    LEFT JOIN servers ON storage_buckets.server_id = servers.id
  UNION
    SELECT 'storage_pool' AS kind, storage_pools.id, clusters.name AS cluster_name, NULL AS server_name, NULL AS project_name, NULL AS parent_name, storage_pools.name, storage_pools.object, storage_pools.last_updated
    FROM storage_pools
    INNER JOIN clusters ON storage_pools.cluster_id = clusters.id
  UNION
    SELECT 'storage_volume' AS kind, storage_volumes.id, clusters.name AS cluster_name, servers.name AS server_name, storage_volumes.project_name, storage_volumes.storage_pool_name AS parent_name, storage_volumes.type || "/" || storage_volumes.name AS name, storage_volumes.object, storage_volumes.last_updated
    FROM storage_volumes
    INNER JOIN clusters ON storage_volumes.cluster_id = clusters.id
    LEFT JOIN servers ON storage_volumes.server_id = servers.id
;
`
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

func updateFromV0(ctx context.Context, tx *sql.Tx) error {
	// v0..v1 the dawn of operations center
	stmt := ``
	_, err := tx.Exec(stmt)
	return MapDBError(err)
}

// withResourcesView wraps stmt with the drop and the restore of the resources view.
// Use it for schema updates to v49 and later.
func withResourcesView(stmt string) string {
	return fmt.Sprintf(`
DROP VIEW resources;

-- Update statement
%s

-- Restore resources view and re-enable foreign key enforcing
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
    SELECT 'network_forward' AS kind, network_forwards.id, network_forwards.uuid, clusters.name AS cluster_name, NULL AS server_name, network_forwards.project_name, network_forwards.network_name AS parent_name, network_forwards.name, network_forwards.object, network_forwards.last_updated
    FROM network_forwards
    INNER JOIN clusters ON network_forwards.cluster_id = clusters.id
  UNION
    SELECT 'network_integration' AS kind, network_integrations.id, network_integrations.uuid, clusters.name AS cluster_name, NULL AS server_name, NULL AS project_name, NULL AS parent_name, network_integrations.name, network_integrations.object, network_integrations.last_updated
    FROM network_integrations
    INNER JOIN clusters ON network_integrations.cluster_id = clusters.id
  UNION
    SELECT 'network_load_balancer' AS kind, network_load_balancers.id, network_load_balancers.uuid, clusters.name AS cluster_name, NULL AS server_name, network_load_balancers.project_name, network_load_balancers.network_name AS parent_name, network_load_balancers.name, network_load_balancers.object, network_load_balancers.last_updated
    FROM network_load_balancers
    INNER JOIN clusters ON network_load_balancers.cluster_id = clusters.id
  UNION
    SELECT 'network_peer' AS kind, network_peers.id, network_peers.uuid, clusters.name AS cluster_name, NULL AS server_name, network_peers.project_name, network_peers.network_name AS parent_name, network_peers.name, network_peers.object, network_peers.last_updated
    FROM network_peers
    INNER JOIN clusters ON network_peers.cluster_id = clusters.id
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
`, stmt)
}

// withResourcesViewPreV49 wraps stmt with the drop and the restore of the resources view
// as of v48. The schema update to v48 uses it. Do not change it.
func withResourcesViewPreV49(stmt string) string {
	return fmt.Sprintf(`
DROP VIEW resources;

-- Update statement
%s

-- Restore resources view and re-enable foreign key enforcing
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
`, stmt)
}

// withResourcesViewPreV48 wraps stmt with the drop and the restore of the resources view
// as of v43. The schema updates to v43 up to v47 use it. Do not change it.
func withResourcesViewPreV48(stmt string) string {
	return fmt.Sprintf(`
DROP VIEW resources;

-- Update statement
%s

-- Restore resources view and re-enable foreign key enforcing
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
`, stmt)
}

// withResourcesViewPreV43 wraps stmt with the drop and the restore of the resources view
// without the uuid column. Schema updates before v43 use it. Do not change it.
func withResourcesViewPreV43(stmt string) string {
	return fmt.Sprintf(`
DROP VIEW resources;

-- Update statement
%s

-- Restore resources view and re-enable foreign key enforcing
CREATE VIEW resources AS
    SELECT 'image' AS kind, images.id, clusters.name AS cluster_name, NULL AS server_name, images.project_name, NULL AS parent_name, images.name, images.object, images.last_updated
    FROM images
    INNER JOIN clusters ON images.cluster_id = clusters.id
  UNION
    SELECT 'instance' AS kind, instances.id, clusters.name AS cluster_name, servers.name AS server_name, instances.project_name, NULL AS parent_name, instances.name, instances.object, instances.last_updated
    FROM instances
    INNER JOIN clusters ON instances.cluster_id = clusters.id
    LEFT JOIN servers ON instances.server_id = servers.id
  UNION
    SELECT 'network' AS kind, networks.id, clusters.name AS cluster_name, NULL AS server_name, networks.project_name, NULL AS parent_name, networks.name, networks.object, networks.last_updated
    FROM networks
    INNER JOIN clusters ON networks.cluster_id = clusters.id
  UNION
    SELECT 'network_acl' AS kind, network_acls.id, clusters.name AS cluster_name, NULL AS server_name, network_acls.project_name, NULL AS parent_name, network_acls.name, network_acls.object, network_acls.last_updated
    FROM network_acls
    INNER JOIN clusters ON network_acls.cluster_id = clusters.id
  UNION
    SELECT 'network_forward' AS kind, network_forwards.id, clusters.name AS cluster_name, NULL AS server_name, networks.project_name, network_forwards.network_name AS parent_name, network_forwards.name, network_forwards.object, network_forwards.last_updated
    FROM network_forwards
    INNER JOIN clusters ON network_forwards.cluster_id = clusters.id
    LEFT JOIN networks ON network_forwards.network_name = networks.name
  UNION
    SELECT 'network_integration' AS kind, network_integrations.id, clusters.name AS cluster_name, NULL AS server_name, NULL AS project_name, NULL AS parent_name, network_integrations.name, network_integrations.object, network_integrations.last_updated
    FROM network_integrations
    INNER JOIN clusters ON network_integrations.cluster_id = clusters.id
  UNION
    SELECT 'network_load_balancer' AS kind, network_load_balancers.id, clusters.name AS cluster_name, NULL AS server_name, networks.project_name, network_load_balancers.network_name AS parent_name, network_load_balancers.name, network_load_balancers.object, network_load_balancers.last_updated
    FROM network_load_balancers
    INNER JOIN clusters ON network_load_balancers.cluster_id = clusters.id
    LEFT JOIN networks ON network_load_balancers.network_name = networks.name
  UNION
    SELECT 'network_peer' AS kind, network_peers.id, clusters.name AS cluster_name, NULL AS server_name, networks.project_name, network_peers.network_name AS parent_name, network_peers.name, network_peers.object, network_peers.last_updated
    FROM network_peers
    INNER JOIN clusters ON network_peers.cluster_id = clusters.id
    LEFT JOIN networks ON network_peers.network_name = networks.name
  UNION
    SELECT 'network_zone' AS kind, network_zones.id, clusters.name AS cluster_name, NULL AS server_name, network_zones.project_name, NULL AS parent_name, network_zones.name, network_zones.object, network_zones.last_updated
    FROM network_zones
    INNER JOIN clusters ON network_zones.cluster_id = clusters.id
  UNION
    SELECT 'profile' AS kind, profiles.id, clusters.name AS cluster_name, NULL AS server_name, profiles.project_name, NULL AS parent_name, profiles.name, profiles.object, profiles.last_updated
    FROM profiles
    INNER JOIN clusters ON profiles.cluster_id = clusters.id
  UNION
    SELECT 'project' AS kind, projects.id, clusters.name AS cluster_name, NULL AS server_name, projects.name AS project_name, NULL AS parent_name, projects.name, projects.object, projects.last_updated
    FROM projects
    INNER JOIN clusters ON projects.cluster_id = clusters.id
  UNION
    SELECT 'storage_bucket' AS kind, storage_buckets.id, clusters.name AS cluster_name, servers.name AS server_name, storage_buckets.project_name, storage_buckets.storage_pool_name AS parent_name, storage_buckets.name, storage_buckets.object, storage_buckets.last_updated
    FROM storage_buckets
    INNER JOIN clusters ON storage_buckets.cluster_id = clusters.id
    LEFT JOIN servers ON storage_buckets.server_id = servers.id
  UNION
    SELECT 'storage_pool' AS kind, storage_pools.id, clusters.name AS cluster_name, NULL AS server_name, NULL AS project_name, NULL AS parent_name, storage_pools.name, storage_pools.object, storage_pools.last_updated
    FROM storage_pools
    INNER JOIN clusters ON storage_pools.cluster_id = clusters.id
  UNION
    SELECT 'storage_volume' AS kind, storage_volumes.id, clusters.name AS cluster_name, servers.name AS server_name, storage_volumes.project_name, storage_volumes.storage_pool_name AS parent_name, storage_volumes.type || "/" || storage_volumes.name AS name, storage_volumes.object, storage_volumes.last_updated
    FROM storage_volumes
    INNER JOIN clusters ON storage_volumes.cluster_id = clusters.id
    LEFT JOIN servers ON storage_volumes.server_id = servers.id
;
`, stmt)
}
