package database

var postgresMigrations = []string{
	"", // migration #0 is reserved for schema initialization
	`ALTER TABLE "Network" ALTER COLUMN nick DROP NOT NULL`,
	`
		CREATE TYPE sasl_mechanism AS ENUM ('PLAIN', 'EXTERNAL');
		ALTER TABLE "Network"
			ALTER COLUMN sasl_mechanism
			TYPE sasl_mechanism
			USING sasl_mechanism::sasl_mechanism;
	`,
	`
		CREATE TABLE "ReadReceipt" (
			id SERIAL PRIMARY KEY,
			network INTEGER NOT NULL REFERENCES "Network"(id) ON DELETE CASCADE,
			target VARCHAR(255) NOT NULL,
			timestamp TIMESTAMP WITH TIME ZONE NOT NULL,
			UNIQUE(network, target)
		);
	`,
	`
		CREATE TABLE "WebPushConfig" (
			id SERIAL PRIMARY KEY,
			created_at TIMESTAMP WITH TIME ZONE NOT NULL,
			vapid_key_public TEXT NOT NULL,
			vapid_key_private TEXT NOT NULL,
			UNIQUE(vapid_key_public)
		);

		CREATE TABLE "WebPushSubscription" (
			id SERIAL PRIMARY KEY,
			created_at TIMESTAMP WITH TIME ZONE NOT NULL,
			updated_at TIMESTAMP WITH TIME ZONE NOT NULL,
			network INTEGER REFERENCES "Network"(id) ON DELETE CASCADE,
			endpoint TEXT NOT NULL,
			key_vapid TEXT,
			key_auth TEXT,
			key_p256dh TEXT,
			UNIQUE(network, endpoint)
		);
	`,
	`
		ALTER TABLE "WebPushSubscription"
		ADD COLUMN "user" INTEGER
		REFERENCES "User"(id) ON DELETE CASCADE
	`,
	`ALTER TABLE "User" ADD COLUMN nick VARCHAR(255)`,
	// Before this migration, a bug swapped user and network, so empty the
	// web push subscriptions table
	`
		DELETE FROM "WebPushSubscription";
		ALTER TABLE "WebPushSubscription"
		ALTER COLUMN "user"
		SET NOT NULL;
	`,
	`ALTER TABLE "Network" ADD COLUMN auto_away BOOLEAN NOT NULL DEFAULT TRUE`,
	`ALTER TABLE "Network" ADD COLUMN certfp TEXT`,
	`ALTER TABLE "User" ADD COLUMN created_at TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT now()`,
	`ALTER TABLE "User" ADD COLUMN enabled BOOLEAN NOT NULL DEFAULT TRUE`,
	`ALTER TABLE "User" ADD COLUMN downstream_interacted_at TIMESTAMP WITH TIME ZONE`,
	`
		CREATE TABLE "MessageTarget" (
			id SERIAL PRIMARY KEY,
			network INTEGER NOT NULL REFERENCES "Network"(id) ON DELETE CASCADE,
			target TEXT NOT NULL,
			UNIQUE(network, target)
		);
		CREATE TEXT SEARCH DICTIONARY search_simple_dictionary (
			TEMPLATE = pg_catalog.simple
		);
		CREATE TEXT SEARCH CONFIGURATION @SCHEMA_PREFIX@search_simple ( COPY = pg_catalog.simple );
		ALTER TEXT SEARCH CONFIGURATION @SCHEMA_PREFIX@search_simple ALTER MAPPING FOR asciiword, asciihword, hword_asciipart, hword, hword_part, word WITH @SCHEMA_PREFIX@search_simple_dictionary;
		CREATE TABLE "Message" (
			id SERIAL PRIMARY KEY,
			target INTEGER NOT NULL REFERENCES "MessageTarget"(id) ON DELETE CASCADE,
			raw TEXT NOT NULL,
			time TIMESTAMP WITH TIME ZONE NOT NULL,
			sender TEXT NOT NULL,
			text TEXT,
			text_search tsvector GENERATED ALWAYS AS (to_tsvector('@SCHEMA_PREFIX@search_simple', text)) STORED
		);
		CREATE INDEX "MessageIndex" ON "Message" (target, time);
		CREATE INDEX "MessageSearchIndex" ON "Message" USING GIN (text_search);
	`,
	`ALTER TABLE "User" ADD COLUMN max_networks INTEGER NOT NULL DEFAULT -1`,
	`
		ALTER TABLE "MessageTarget" ADD COLUMN pinned BOOLEAN NOT NULL DEFAULT FALSE;
		ALTER TABLE "MessageTarget" ADD COLUMN muted BOOLEAN NOT NULL DEFAULT FALSE;
	`,
	`
		CREATE INDEX "Network_user_index" ON "Network" ("user");
		CREATE INDEX "Channel_network_index" ON "Channel" (network);
		CREATE INDEX "DeliveryReceipt_network_index" ON "DeliveryReceipt" (network);
		CREATE INDEX "ReadReceipt_network_index" ON "ReadReceipt" (network);
		CREATE INDEX "WebPushSubscription_user_index" ON "WebPushSubscription" ("user");
		CREATE INDEX "WebPushSubscription_network_index" ON "WebPushSubscription" (network);
		CREATE INDEX "MessageTarget_network_index" ON "MessageTarget" (network);
		CREATE INDEX "Message_target_index" ON "MessageTarget" (target);
	`,
	`ALTER TABLE "MessageTarget" ADD COLUMN blocked BOOLEAN NOT NULL DEFAULT FALSE`,
	`
		CREATE TABLE "DeviceCertificate" (
			id SERIAL PRIMARY KEY,
			"user" INTEGER NOT NULL REFERENCES "User"(id) ON DELETE CASCADE,
			label TEXT NOT NULL,
			fingerprint BYTEA NOT NULL UNIQUE,
			last_used TIMESTAMP WITH TIME ZONE NOT NULL
		);
	`,
	`ALTER TABLE "DeviceCertificate" ADD COLUMN last_ip TEXT NOT NULL DEFAULT ''`,
	`ALTER TABLE "Network" ADD COLUMN tls_insecure_skip_verify BOOLEAN NOT NULL DEFAULT FALSE`,
	`
		CREATE TABLE "DebugTarget" (
			id SERIAL PRIMARY KEY,
			"user" INTEGER NOT NULL REFERENCES "User"(id) ON DELETE CASCADE,
			network TEXT NOT NULL DEFAULT '',
			UNIQUE("user", network)
		);
	`,
	`
		CREATE TABLE "PluginData" (
			id SERIAL PRIMARY KEY,
			"user" INTEGER NOT NULL REFERENCES "User"(id) ON DELETE CASCADE,
			plugin TEXT NOT NULL,
			network INTEGER NOT NULL DEFAULT 0,
			kind TEXT NOT NULL,
			key TEXT NOT NULL,
			value TEXT NOT NULL,
			UNIQUE("user", plugin, network, kind, key)
		);
	`,
	`
CREATE TABLE server_plugin (
	name TEXT PRIMARY KEY NOT NULL,
	config TEXT NOT NULL,
	position INTEGER NOT NULL
);
CREATE TABLE server_setting (
	key TEXT PRIMARY KEY NOT NULL,
	value TEXT NOT NULL
);
	`,
	`
		ALTER TABLE "User" ADD COLUMN history_id TEXT NOT NULL DEFAULT '';
		UPDATE "User" SET history_id = md5(random()::text || random()::text || id::text);
		CREATE UNIQUE INDEX User_history_id ON "User"(history_id) WHERE history_id <> '';
		ALTER TABLE "Network" ADD COLUMN history_id TEXT NOT NULL DEFAULT '';
		UPDATE "Network" SET history_id = md5(random()::text || random()::text || id::text);
		CREATE UNIQUE INDEX Network_history_id ON "Network"(history_id) WHERE history_id <> '';
	`,
	`ALTER TABLE "Network" ADD COLUMN proxy TEXT`,
	`
		ALTER TABLE "User" ADD COLUMN away_message TEXT;
		ALTER TABLE "User" ADD COLUMN away_delay INTEGER NOT NULL DEFAULT 0;
		ALTER TABLE "User" ADD COLUMN away_nick VARCHAR(255);
		ALTER TABLE "User" ADD COLUMN buffextras BOOLEAN NOT NULL DEFAULT FALSE;
		ALTER TABLE "Network" ADD COLUMN away_message TEXT;
		ALTER TABLE "Network" ADD COLUMN away_delay INTEGER NOT NULL DEFAULT -1;
		ALTER TABLE "Network" ADD COLUMN away_nick VARCHAR(255);
		ALTER TABLE "Network" ADD COLUMN buffextras BOOLEAN;
	`,
	`
CREATE TABLE server_plugin_data (
	plugin TEXT NOT NULL,
	key TEXT NOT NULL,
	value TEXT NOT NULL,
	PRIMARY KEY (plugin, key)
);
	`,
	postgresIndexedMsgIDMigration,
	`
CREATE TABLE AppPassword (
    id TEXT PRIMARY KEY NOT NULL,
    user_id INTEGER NOT NULL REFERENCES "User"(id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    digest TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL,
    UNIQUE (user_id, name)
);
	`,
	`
CREATE TABLE BrowserTOTP (
    user_id INTEGER PRIMARY KEY REFERENCES "User"(id) ON DELETE CASCADE,
    secret TEXT NOT NULL,
    last_counter BIGINT NOT NULL,
    recovery_hashes TEXT NOT NULL
);
	`,
	`
CREATE TABLE AdminAudit (
    id BIGSERIAL PRIMARY KEY,
    time TIMESTAMPTZ NOT NULL,
    surface TEXT NOT NULL,
    actor TEXT NOT NULL,
    action TEXT NOT NULL,
    target TEXT NOT NULL,
    outcome TEXT NOT NULL
);
CREATE INDEX AdminAuditTimeIndex ON AdminAudit(time);
	`,
	`
		ALTER TABLE "Network" ADD COLUMN sasl_external_pending_cert BYTEA;
		ALTER TABLE "Network" ADD COLUMN sasl_external_pending_key BYTEA;
	`,
	`
		ALTER TABLE "Network" ADD COLUMN sts_host VARCHAR(255);
		ALTER TABLE "Network" ADD COLUMN sts_port INTEGER;
		ALTER TABLE "Network" ADD COLUMN sts_expires_at TIMESTAMP WITH TIME ZONE;
	`,
	`CREATE INDEX MessageTimeIndex ON "Message" (time);`,
}

const postgresIndexedMsgIDMigration = `
	ALTER TABLE "Message" ADD COLUMN msgid TEXT;
	CREATE INDEX MessageMsgIDIndex ON "Message"(target, md5(msgid)) WHERE msgid IS NOT NULL;
`
