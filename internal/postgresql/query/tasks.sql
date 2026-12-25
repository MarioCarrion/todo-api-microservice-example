-- name: SelectTask :one
SELECT
  id,
  description,
  priority,
  start_date,
  due_date,
  done
FROM
  tasks
WHERE
  id = @id
LIMIT 1;

-- name: InsertTask :one
INSERT INTO tasks (
  description,
  priority,
  start_date,
  due_date
)
VALUES (
  @description,
  @priority,
  @start_date,
  @due_date
)
RETURNING id;

-- name: UpdateTask :one
-- NULL arguments keep the stored value. Dates are replaced as a pair when "update_dates" is true,
-- so a NULL date clears it.
UPDATE tasks SET
  description = COALESCE(sqlc.narg(description), description),
  priority    = COALESCE(sqlc.narg(priority), priority),
  start_date  = CASE WHEN @update_dates::boolean THEN sqlc.narg(start_date) ELSE start_date END,
  due_date    = CASE WHEN @update_dates::boolean THEN sqlc.narg(due_date) ELSE due_date END,
  done        = COALESCE(sqlc.narg(done), done)
WHERE id = @id
RETURNING id AS res;

-- name: DeleteTask :one
DELETE FROM
  tasks
WHERE
  id = @id
RETURNING id AS res;
