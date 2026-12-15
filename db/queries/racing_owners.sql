-- name: OwnerState :one
SELECT * FROM racing_owner_state WHERE id = 1;

-- name: OwnerBootstrapDirty :one
SELECT EXISTS(SELECT 1 FROM racing_owners) OR EXISTS(SELECT 1 FROM racing_horse_ownerships)
  OR EXISTS(SELECT 1 FROM racing_race_owners)
  OR EXISTS(SELECT 1 FROM racing_management_audit WHERE operation IN ('owner-init', 'owner-bind', 'owner-change')) AS dirty;

-- name: OwnerBindingDirty :one
SELECT EXISTS(SELECT 1 FROM racing_horse_ownerships)
  OR EXISTS(SELECT 1 FROM racing_race_owners)
  OR EXISTS(SELECT 1 FROM racing_management_audit WHERE operation IN ('owner-bind', 'owner-change')) AS dirty;

-- name: OwnerLegacyBoundary :one
SELECT id FROM racing_finance_races ORDER BY id DESC LIMIT 1;

-- name: CreateOwnerState :exec
INSERT INTO racing_owner_state (id,revision,next_owner_id,bound_us,legacy_through)
VALUES (1,1,2,0,?);

-- name: BindOwnerState :execrows
UPDATE racing_owner_state SET bound_us=?,revision=revision+1 WHERE id=1 AND bound_us=0;

-- name: AdvanceOwnerState :execrows
UPDATE racing_owner_state SET next_owner_id=?,revision=revision+1 WHERE id=1 AND revision=? AND bound_us>0;

-- name: ListRacingOwners :many
SELECT * FROM racing_owners ORDER BY owner_id;

-- name: CreateRacingOwner :exec
INSERT INTO racing_owners (owner_id,kind,display_name,crown,placement,revision,created_us,updated_us)
VALUES (?,?,?,?,?,1,?,?);

-- name: EditRacingOwner :execrows
UPDATE racing_owners SET display_name=?,crown=?,placement=?,updated_us=?,revision=revision+1
WHERE owner_id=? AND revision=?;

-- name: OwnerHistory :many
SELECT * FROM racing_horse_ownerships ORDER BY horse_id,valid_from_us;

-- name: CurrentOwners :many
SELECT h.horse_id,h.owner_id,h.ownership_id,h.valid_from_us,o.display_name,o.kind,o.updated_us
FROM racing_horse_ownerships h
JOIN racing_owners o ON o.owner_id=h.owner_id
JOIN racing_owner_state s ON s.id=1 AND s.bound_us>0
WHERE h.active=1 ORDER BY h.horse_id;

-- name: BeginOwnership :exec
INSERT INTO racing_horse_ownerships (horse_id,owner_id,valid_from_us,active) VALUES (?,?,?,1);

-- name: CloseOwnership :execrows
UPDATE racing_horse_ownerships SET valid_to_us=?,active=NULL
WHERE ownership_id=? AND horse_id=? AND owner_id=? AND active=1;

-- name: SaveOwnerSnapshot :exec
INSERT INTO racing_race_owners (race_id,stage,horse_id,owner_id,ownership_id,display_name,frozen_us)
VALUES (?,?,?,?,?,?,?);

-- name: RaceOwnerSnapshots :many
SELECT s.legacy_through,s.bound_us,r.horse_id,r.owner_id,r.ownership_id,r.stage,r.display_name,r.frozen_us
FROM racing_owner_state s LEFT JOIN racing_race_owners r ON r.race_id=?
WHERE s.id=1 ORDER BY r.stage,r.horse_id;

-- name: OwnerStarters :many
SELECT race_id,horse_id,owner_id FROM racing_race_owners WHERE stage='start' ORDER BY race_id,horse_id;

-- name: OwnerRaceLocks :many
SELECT id,frozen FROM racing_finance_races
WHERE state NOT IN ('Settled','Refunded') AND (frozen IS NOT NULL OR opened_us>0 OR state IN ('BettingOpen','BettingClosed','Running','ResultConfirmed'))
ORDER BY id;

-- name: OwnerChangeReceipt :one
SELECT after_state FROM racing_management_audit WHERE interaction_id=? AND operation='owner-change';

-- name: OwnerSnapshotGap :one
SELECT EXISTS(
  SELECT 1 FROM racing_finance_races r
  JOIN racing_owner_state s ON s.id=1
  WHERE r.id>s.legacy_through AND (r.frozen IS NOT NULL OR r.opened_us>0 OR r.actual_start_us>0) AND (
    COALESCE(JSON_LENGTH(r.frozen,'$.Input.Entries'),0)=0 OR
    JSON_LENGTH(r.frozen,'$.Input.Entries')<>(SELECT COUNT(*) FROM racing_race_owners o WHERE o.race_id=r.id AND o.stage='open' AND o.frozen_us=r.opened_us) OR
    IF(r.actual_start_us=0,0,JSON_LENGTH(r.frozen,'$.Input.Entries'))<>(SELECT COUNT(*) FROM racing_race_owners a WHERE a.race_id=r.id AND a.stage='start' AND a.frozen_us=r.actual_start_us)
  )
) AS missing;

-- name: ProfileOwnerSnapshots :many
SELECT s.legacy_through,s.bound_us,r.horse_id,r.owner_id,r.display_name,r.frozen_us
FROM racing_owner_state s LEFT JOIN racing_race_owners r ON r.race_id=? AND r.stage='open'
WHERE s.id=1 ORDER BY r.horse_id;
