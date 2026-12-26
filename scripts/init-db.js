import { readFile } from 'node:fs/promises';
import mysql from 'mysql2/promise';
import { upgradeSchema } from './schema-upgrade.js';

const sql = await readFile(new URL('../database/schema.sql', import.meta.url), 'utf8');
const connection = await mysql.createConnection({
  host: process.env.DB_HOST || '127.0.0.1',
  port: Number(process.env.DB_PORT || 3306),
  user: process.env.DB_USER,
  password: process.env.DB_PASSWORD,
  multipleStatements: true,
  charset: 'utf8mb4'
});
try {
  await connection.query(sql);
  await upgradeSchema(connection, process.env.DB_NAME || 'jianzhi');
  console.log('数据库 jianzhi schema 已创建/确认。');
} finally {
  await connection.end();
}
