-- Backfill the SIMPUS visit age fields.
--
-- `visits` stores the *remaining* age, not the date of birth parts:
--   umur       whole years
--   bulanlahir leftover months (0-11)
--   harilahir  leftover days (0-30)
--
-- Rows written by the APM before the fix in internal/service/age.go contain the
-- day and month of birth instead, so SIMPUS renders a wrong age (for example
-- "0 Thn 1 Bln 9 Hr" instead of "0 Thn 11 Bln 5 Hr").
--
-- This script computes the official values with a port of Simpus::hitung_usia()
-- and Simpus::kelompok_umur(), shows what would change, and only then offers
-- the UPDATE. Read every section before running anything.
--
-- The tables are MyISAM: there is no rollback. Take a backup first:
--
--   mysqldump -u root -p --lock-tables --no-create-info \
--     simpus visits > visits_age_backup.sql
--
-- Run the whole file in one session (the temporary table is session scoped):
--
--   mysql -u root -p simpus < scripts/backfill_visits_age.sql
--
-- The UPDATE at the bottom is commented out on purpose.

-- ---------------------------------------------------------------------------
-- 1. Materialise the computed values for every usable row.
-- ---------------------------------------------------------------------------

DROP TEMPORARY TABLE IF EXISTS tmp_visits_age;

CREATE TEMPORARY TABLE tmp_visits_age (
  id             INT UNSIGNED NOT NULL PRIMARY KEY,
  patient_id     CHAR(11) NOT NULL,
  tanggal        DATE NOT NULL,
  dob            DATE NOT NULL,
  old_umur       INT,
  old_bulanlahir INT,
  old_harilahir  INT,
  old_groupage   INT,
  umur           INT NOT NULL,
  bulanlahir     INT NOT NULL,
  harilahir      INT NOT NULL,
  groupage       INT NOT NULL,
  changed        TINYINT NOT NULL,
  apm_signature  TINYINT NOT NULL,
  KEY (tanggal),
  KEY (changed),
  KEY (apm_signature)
) ENGINE=MyISAM;

-- Read the nested queries from the inside out:
--   n  normalise the date of birth the way mktime() does
--   d  whole years and leftover months
--   a  anchor date: birth date plus those years and months
--   f  leftover days, taken as an absolute difference like datediff('d')
--   g  groupage and the two flags this script needs
INSERT INTO tmp_visits_age (
  id, patient_id, tanggal, dob,
  old_umur, old_bulanlahir, old_harilahir, old_groupage,
  umur, bulanlahir, harilahir, groupage, changed, apm_signature
)
SELECT
  h.id, h.patient_id, h.tanggal, h.dob,
  h.old_umur, h.old_bulanlahir, h.old_harilahir, h.old_groupage,
  h.umur, h.bulanlahir, h.harilahir, h.groupage,
  h.changed, h.apm_signature
FROM (
  SELECT
    g.*,
    (
      IFNULL(g.old_umur, -1)        <> IFNULL(g.umur, -1)
      OR IFNULL(g.old_bulanlahir, -1) <> IFNULL(g.bulanlahir, -1)
      OR IFNULL(g.old_harilahir, -1)  <> IFNULL(g.harilahir, -1)
      OR IFNULL(g.old_groupage, -1)   <> IFNULL(g.groupage, -1)
    ) AS changed,
    (
      IFNULL(g.old_harilahir, -1)  = DAY(g.dob)
      AND IFNULL(g.old_bulanlahir, -1) = MONTH(g.dob)
      AND IFNULL(g.old_umur, -1)       = g.umur
    ) AS apm_signature
  FROM (
  SELECT
    f.*,
    CASE
      WHEN f.bulanlahir = 0 AND f.umur = 0 AND f.harilahir >= 0 AND f.harilahir <= 7  THEN 1
      WHEN f.bulanlahir = 0 AND f.umur = 0 AND f.harilahir >= 8 AND f.harilahir <= 30 THEN 2
      WHEN f.bulanlahir <> 0 AND f.umur = 0 THEN 3
      WHEN f.umur >= 1  AND f.umur <= 4  THEN 4
      WHEN f.umur >= 5  AND f.umur <= 9  THEN 5
      WHEN f.umur >= 10 AND f.umur <= 14 THEN 6
      WHEN f.umur >= 15 AND f.umur <= 19 THEN 7
      WHEN f.umur >= 20 AND f.umur <= 44 THEN 8
      WHEN f.umur >= 45 AND f.umur <= 54 THEN 9
      WHEN f.umur >= 55 AND f.umur <= 59 THEN 10
      WHEN f.umur >= 60 AND f.umur <= 69 THEN 11
      ELSE 12
    END AS groupage
  FROM (
    SELECT
      a.*,
      CASE WHEN a.tanggal <= a.dob THEN 0 ELSE
        ABS(DATEDIFF(a.tanggal, a.anchor))
      END AS harilahir
    FROM (
      SELECT
        d.*,
        DATE_ADD(
          DATE_ADD(MAKEDATE(YEAR(d.dob) + d.umur, 1), INTERVAL (MONTH(d.dob) + d.bulanlahir - 1) MONTH),
          INTERVAL (DAY(d.dob) - 1) DAY
        ) AS anchor
      FROM (
        SELECT
          n.*,
          CASE WHEN n.tanggal <= n.dob THEN 0 ELSE
            YEAR(n.tanggal) - YEAR(n.dob)
            - IF(MONTH(n.dob) > MONTH(n.tanggal)
                 OR (MONTH(n.dob) = MONTH(n.tanggal) AND DAY(n.dob) > DAY(n.tanggal)), 1, 0)
          END AS umur,
          CASE WHEN n.tanggal <= n.dob THEN 0 ELSE
            MOD(
              (YEAR(n.tanggal) * 12 + MONTH(n.tanggal))
              - (YEAR(n.dob) * 12 + MONTH(n.dob))
              - IF(DAY(n.dob) > DAY(n.tanggal), 1, 0)
            , 12)
          END AS bulanlahir
        FROM (
          SELECT
            v.id,
            v.patient_id,
            v.tanggal,
            v.umur        AS old_umur,
            v.bulanlahir  AS old_bulanlahir,
            v.harilahir   AS old_harilahir,
            v.groupage_id AS old_groupage,
            p.tgl_lahir,
            -- Simpus::hitung_usia() normalises the birth date through mktime(),
            -- so a zero day or month rolls into the neighbouring month.
            DATE_ADD(
              DATE_ADD(MAKEDATE(YEAR(p.tgl_lahir), 1), INTERVAL (MONTH(p.tgl_lahir) - 1) MONTH),
              INTERVAL (DAY(p.tgl_lahir) - 1) DAY
            ) AS dob
          FROM visits v
          JOIN patients p ON p.id = v.patient_id
          WHERE p.tgl_lahir >= '1000-01-01'
            AND v.tanggal   >= '1000-01-01'
        ) n
      ) d
    ) a
  ) f
  ) g
) h;

-- ---------------------------------------------------------------------------
-- 2. Preview. Nothing below this line writes to `visits` until section 4.
-- ---------------------------------------------------------------------------

-- 2a. Overall impact.
SELECT
  COUNT(*)                       AS rows_evaluated,
  SUM(changed)                   AS rows_that_would_change,
  SUM(apm_signature)             AS apm_signature_rows,
  SUM(apm_signature AND changed) AS apm_signature_wrong
FROM tmp_visits_age;

-- 2b. The recommended scope, grouped by year. These are the rows whose stored
--     values match exactly what the old APM wrote (day and month of birth),
--     so they are safe to rewrite without touching records another writer
--     produced.
SELECT
  YEAR(tanggal) AS visit_year,
  COUNT(*)      AS apm_signature_rows,
  SUM(changed)  AS wrong_rows
FROM tmp_visits_age
WHERE apm_signature = 1
GROUP BY YEAR(tanggal)
ORDER BY visit_year;

-- 2c. What the recommended scope would write. Check that umur/bulanlahir/
--     harilahir now look like a remaining age, not a birth date.
SELECT
  id, patient_id, tanggal, dob,
  old_umur, old_bulanlahir, old_harilahir, old_groupage,
  umur, bulanlahir, harilahir, groupage
FROM tmp_visits_age
WHERE apm_signature = 1 AND changed = 1
ORDER BY id DESC
LIMIT 100;

-- 2d. Rows that would change but do *not* carry the APM signature. These are
--     older records from another writer, or records whose patient date of
--     birth changed after the visit. Do not rewrite them blindly.
SELECT COUNT(*) AS changed_without_apm_signature
FROM tmp_visits_age
WHERE changed = 1 AND apm_signature = 0;

-- 2e. Rows the script intentionally skips because MySQL cannot represent the
--     date of birth or the visit date.
SELECT COUNT(*) AS skipped_rows
FROM visits v
JOIN patients p ON p.id = v.patient_id
WHERE p.tgl_lahir < '1000-01-01' OR v.tanggal < '1000-01-01';

-- ---------------------------------------------------------------------------
-- 3. Backup reminder.
-- ---------------------------------------------------------------------------
-- Run this before section 4, from a shell, not from the SQL client:
--
--   mysqldump -u root -p --lock-tables --no-create-info \
--     simpus visits > visits_age_backup.sql
--
-- The tables are MyISAM, so an interrupted UPDATE leaves a partially rewritten
-- table with no way to roll back.

-- ---------------------------------------------------------------------------
-- 4. UPDATE (commented out by default).
-- ---------------------------------------------------------------------------
-- Scope: only rows that still look exactly like the old APM output.
-- Remove the `apm_signature` line to rewrite every mismatching row instead,
-- but read 2d first: that set is much larger and includes history that may
-- have been correct when it was written.

/*
UPDATE visits v
JOIN tmp_visits_age t ON t.id = v.id
SET
  v.umur        = t.umur,
  v.bulanlahir  = t.bulanlahir,
  v.harilahir   = t.harilahir,
  v.groupage_id = t.groupage
WHERE t.changed = 1
  AND t.apm_signature = 1;
*/

-- ---------------------------------------------------------------------------
-- 5. Verify after the UPDATE.
-- ---------------------------------------------------------------------------
-- Must return 0 when the recommended scope has been applied.

SELECT COUNT(*) AS remaining_apm_signature_mismatch
FROM tmp_visits_age t
JOIN visits v ON v.id = t.id
WHERE t.apm_signature = 1
  AND (
    IFNULL(v.umur, -1)        <> IFNULL(t.umur, -1)
    OR IFNULL(v.bulanlahir, -1) <> IFNULL(t.bulanlahir, -1)
    OR IFNULL(v.harilahir, -1)  <> IFNULL(t.harilahir, -1)
    OR IFNULL(v.groupage_id, -1) <> IFNULL(t.groupage, -1)
  );

DROP TEMPORARY TABLE IF EXISTS tmp_visits_age;
