import { DatabaseSync } from 'node:sqlite';

import { BufferJSON, initAuthCreds, proto } from '@whiskeysockets/baileys';

export function openAuth(filename) {
  const database = new DatabaseSync(filename);
  database.exec(`PRAGMA secure_delete=ON;
    CREATE TABLE IF NOT EXISTS state (key TEXT PRIMARY KEY, value TEXT NOT NULL);`);
  const select = database.prepare('SELECT value FROM state WHERE key=?');
  const upsert = database.prepare('INSERT INTO state VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value');
  const remove = database.prepare('DELETE FROM state WHERE key=?');
  const read = key => {
    const row = select.get(key);
    return row && JSON.parse(row.value, BufferJSON.reviver);
  };
  const write = (key, value) => upsert.run(key, JSON.stringify(value, BufferJSON.replacer));
  const signalKey = (category, id) => JSON.stringify([category, id]);
  const creds = read('credentials') ?? initAuthCreds();

  return {
    state: {
      creds,
      keys: {
        async get(category, ids) {
          return Object.fromEntries(ids.map(id => {
            const value = read(signalKey(category, id));
            return [id, category === 'app-state-sync-key' && value
              ? proto.Message.AppStateSyncKeyData.fromObject(value)
              : value];
          }));
        },
        async set(changes) {
          database.exec('BEGIN IMMEDIATE');
          try {
            for (const [category, values] of Object.entries(changes)) {
              for (const [id, value] of Object.entries(values)) {
                const key = signalKey(category, id);
                if (value == null) remove.run(key);
                else write(key, value);
              }
            }
            database.exec('COMMIT');
          } catch (error) {
            database.exec('ROLLBACK');
            throw error;
          }
        },
      },
    },
    saveCreds(update) {
      Object.assign(creds, update);
      write('credentials', creds);
    },
    lastPairID() {
      return read('last-pair-id');
    },
    rememberPairID(id) {
      write('last-pair-id', id);
    },
    pendingMessageResult() {
      return read('message-result');
    },
    saveMessageResult(result) {
      if (result) write('message-result', result);
      else remove.run('message-result');
    },
    close() {
      database.close();
    },
  };
}
