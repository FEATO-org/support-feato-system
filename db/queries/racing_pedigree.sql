-- name: PedigreeState :one
SELECT * FROM racing_pedigree_state WHERE id=1;

-- name: PedigreeBootstrapDirty :one
SELECT EXISTS(SELECT 1 FROM racing_pedigree_horses) OR
  EXISTS(SELECT 1 FROM racing_management_audit WHERE operation IN ('pedigree-bind','pedigree-change')) AS dirty;

-- name: StartPedigree :exec
INSERT INTO racing_pedigree_state (id,revision,next_id) VALUES (1,1,1);

-- name: AdvancePedigree :execrows
UPDATE racing_pedigree_state SET revision=revision+1,next_id=? WHERE id=1 AND revision=?;

-- name: AllPedigreeHorses :many
SELECT * FROM racing_pedigree_horses ORDER BY pedigree_horse_id LIMIT 10001;

-- name: CreatePedigreeHorse :exec
INSERT INTO racing_pedigree_horses
  (pedigree_horse_id,race_horse_id,pedigree_name,pedigree_sex,sire_id,dam_id,revision,created_us,updated_us)
VALUES (?,?,?,?,?,?,1,?,?);

-- name: UpdatePedigreeHorse :execrows
UPDATE racing_pedigree_horses SET pedigree_name=?,sire_id=?,dam_id=?,revision=revision+1,updated_us=?
WHERE pedigree_horse_id=? AND revision=?;

-- name: PedigreeChangeReceipt :one
SELECT after_state FROM racing_management_audit WHERE interaction_id=? AND operation='pedigree-change';

-- name: PedigreePreviewUsed :one
SELECT EXISTS(SELECT 1 FROM racing_management_audit WHERE operation='pedigree-change'
  AND JSON_UNQUOTE(JSON_EXTRACT(after_state,'$.from'))=sqlc.arg(preview_id)) AS used;

-- name: CurrentPedigreeParents :many
SELECT h.race_horse_id,h.pedigree_horse_id,h.sire_id,h.dam_id,
  s.race_horse_id AS sire_race_id,s.pedigree_name AS sire_name,s.pedigree_sex AS sire_sex,
  d.race_horse_id AS dam_race_id,d.pedigree_name AS dam_name,d.pedigree_sex AS dam_sex
FROM racing_pedigree_horses h
LEFT JOIN racing_pedigree_horses s ON s.pedigree_horse_id=h.sire_id
LEFT JOIN racing_pedigree_horses d ON d.pedigree_horse_id=h.dam_id
WHERE h.race_horse_id IS NOT NULL;
