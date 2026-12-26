export async function upgradeSchema(connection, databaseName) {
  const [columns] = await connection.query(
    "SELECT COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA=? AND TABLE_NAME='connections'",
    [databaseName]
  );
  const names = new Set(columns.map(column => column.COLUMN_NAME));
  if (!names.has('end_reason')) {
    await connection.query('ALTER TABLE connections ADD COLUMN end_reason VARCHAR(40) NULL AFTER ended_at');
  }
  if (!names.has('ended_by')) {
    await connection.query('ALTER TABLE connections ADD COLUMN ended_by CHAR(36) NULL AFTER end_reason');
  }
}
