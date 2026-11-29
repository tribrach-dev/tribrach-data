-- tables -> add-capacity
ALTER TABLE "zones" ADD COLUMN "capacity" bigint;
ALTER TABLE "zones" ADD CONSTRAINT "006 check zones.capacity.range" CHECK ("capacity" >= 0 AND "capacity" <= 1000);

-- tables -> require-opened
ALTER TABLE "zones" ALTER COLUMN "opened" SET NOT NULL;

-- tables -> drop-notes
ALTER TABLE "notes" DROP CONSTRAINT "fk notes.zone->zones";
DROP TABLE "notes";

-- tables -> unique-plate
ALTER TABLE "sessions" ADD CONSTRAINT "unique sessions.plate" UNIQUE ("plate");

