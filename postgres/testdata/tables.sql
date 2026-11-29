CREATE TABLE "zones" (
  "id" text NOT NULL,
  "name" text NOT NULL,
  "rate" bigint NOT NULL,
  "kind" text NOT NULL,
  "opened" bigint,
  CONSTRAINT "001 check zones.id.pattern" CHECK ("id" COLLATE "C" ~ '^[a-z0-9][a-z0-9-]*$'),
  CONSTRAINT "002 check zones.name.length" CHECK (char_length("name") >= 1 AND char_length("name") <= 40),
  CONSTRAINT "003 check zones.rate.range" CHECK ("rate" >= 0 AND "rate" <= 10000),
  CONSTRAINT "004 check zones.kind.oneOf" CHECK ("kind" IN ('street', 'garage')),
  CONSTRAINT "005 check zones.opened.range" CHECK ("opened" >= -62167219200 AND "opened" <= 253402300799),
  CONSTRAINT "pk zones" PRIMARY KEY ("id")
);

CREATE TABLE "sessions" (
  "id" text NOT NULL,
  "zone" text NOT NULL,
  "plate" text NOT NULL,
  "minutes" bigint NOT NULL,
  "started" bigint NOT NULL,
  "version" bigint NOT NULL,
  "meta" jsonb,
  CONSTRAINT "001 check sessions.zone.pattern" CHECK ("zone" COLLATE "C" ~ '^[a-z0-9][a-z0-9-]*$'),
  CONSTRAINT "002 check sessions.plate.length" CHECK (char_length("plate") >= 2 AND char_length("plate") <= 8),
  CONSTRAINT "003 check sessions.plate.pattern" CHECK ("plate" COLLATE "C" ~ '^[A-Z0-9]+$'),
  CONSTRAINT "004 check sessions.minutes.range" CHECK ("minutes" >= 15 AND "minutes" <= 240),
  CONSTRAINT "005 check sessions.minutes.multipleOf" CHECK ("minutes" % 15 = 0),
  CONSTRAINT "006 check sessions.started.range" CHECK ("started" >= -62167219200 AND "started" <= 253402300799),
  CONSTRAINT "007 check sessions.version.equals" CHECK ("version" = 2),
  CONSTRAINT "pk sessions" PRIMARY KEY ("id"),
  CONSTRAINT "unique sessions.zone,plate,started" UNIQUE ("zone", "plate", "started"),
  CONSTRAINT "fk sessions.zone->zones" FOREIGN KEY ("zone") REFERENCES "zones" ("id") ON DELETE CASCADE
);

CREATE TABLE "receipts" (
  "id" text NOT NULL,
  "session" text NOT NULL,
  "amount" bigint NOT NULL,
  "paid" boolean NOT NULL,
  CONSTRAINT "001 check receipts.amount.range" CHECK ("amount" >= 0),
  CONSTRAINT "pk receipts" PRIMARY KEY ("id"),
  CONSTRAINT "fk receipts.session->sessions" FOREIGN KEY ("session") REFERENCES "sessions" ("id") ON DELETE RESTRICT
);

CREATE TABLE "notes" (
  "id" bigint NOT NULL,
  "zone" text,
  "text" text NOT NULL,
  CONSTRAINT "001 check notes.id.range" CHECK ("id" >= 1),
  CONSTRAINT "002 check notes.zone.pattern" CHECK ("zone" COLLATE "C" ~ '^[a-z0-9][a-z0-9-]*$'),
  CONSTRAINT "003 check notes.text.length" CHECK (char_length("text") >= 1 AND char_length("text") <= 200),
  CONSTRAINT "pk notes" PRIMARY KEY ("id"),
  CONSTRAINT "fk notes.zone->zones" FOREIGN KEY ("zone") REFERENCES "zones" ("id") ON DELETE SET NULL
);
