import { chmod, mkdir, readFile } from 'node:fs/promises';
import { setTimeout as delay } from 'node:timers/promises';

import makeWASocket, { Browsers, DisconnectReason } from '@whiskeysockets/baileys';
import pino from 'pino';
import QRCode from 'qrcode';

import { openAuth } from './auth.mjs';

const connectorURL = 'https://hirayama-suporte.vercel.app/api/v2/integrations/whatsapp/connector';
const qrLifetimeMs = 45_000;
const pairingWindowMs = 120_000;
const terminal = new Set([
  DisconnectReason.loggedOut, DisconnectReason.badSession, DisconnectReason.multideviceMismatch,
  DisconnectReason.connectionReplaced, DisconnectReason.forbidden,
]);
const logger = pino({ level: 'silent' });

async function relay(token, body, signal) {
  const response = await fetch(connectorURL, {
    method: 'POST',
    redirect: 'error',
    signal: AbortSignal.any([signal, AbortSignal.timeout(8_000)]),
    headers: {
      'X-Hirayama-Connector-Key': token,
      'Content-Type': 'application/json',
      Accept: 'application/json',
      'Cache-Control': 'no-store',
    },
    body: JSON.stringify(body),
  });
  if (!response.ok || !response.body) throw Error('Falha ao consultar a Central.');
  const chunks = [];
  let size = 0;
  for await (const chunk of response.body) {
    size += chunk.length;
    if (size > 8_192) throw Error('Resposta inesperada da Central.');
    chunks.push(chunk);
  }
  const result = JSON.parse(Buffer.concat(chunks).toString('utf8'));
  if (!result || typeof result !== 'object' || Array.isArray(result)) {
    throw Error('Resposta inválida da Central.');
  }
  return result;
}

async function main() {
  process.umask(0o077);
  const token = (await readFile('/run/secrets/hirayama_whatsapp_connector_key', 'utf8')).trim();
  if (!/^[0-9a-f]{64}$/i.test(token)) throw Error('Chave da Central inválida.');
  await mkdir('/state', { recursive: true, mode: 0o700 });
  await chmod('/state', 0o700);
  const auth = openAuth('/state/whatsapp.sqlite');
  const shutdown = new AbortController();
  const stop = () => shutdown.abort();
  process.once('SIGINT', stop);
  process.once('SIGTERM', stop);

  let socket;
  let connected = false;
  let retryBlocked = false;
  let retryAt = 0;
  let retryCount = 0;
  let active = null;
  let lastPairID = auth.lastPairID();
  let qr = null;
  let qrUpdate = 0;
  let pollAt = 0;
  let failedPoll = false;
  let pollImmediately = false;
  const hasSession = () => Boolean(auth.state.creds.me?.id);

  function endSocket() {
    const current = socket;
    socket = undefined;
    connected = false;
    qr = null;
    qrUpdate++;
    current?.end(undefined);
  }

  function scheduleRetry(reason) {
    retryCount++;
    retryAt = Date.now() + (reason === DisconnectReason.restartRequired
      ? 250 : Math.min(30_000, 1000 * 2 ** Math.min(retryCount, 5)));
  }

  function startSocket() {
    const current = makeWASocket({
      auth: auth.state,
      browser: Browsers.ubuntu('Central Hirayama'),
      logger,
      syncFullHistory: false,
      shouldSyncHistoryMessage: () => false,
      shouldIgnoreJid: () => true,
      markOnlineOnConnect: false,
      connectTimeoutMs: 20_000,
      qrTimeout: qrLifetimeMs,
    });
    socket = current;
    current.ev.on('creds.update', update => {
      if (current !== socket || shutdown.signal.aborted) return;
      try {
        auth.saveCreds(update);
      } catch {
        endSocket();
        console.error('Não foi possível salvar o estado da conexão.');
        process.exitCode = 1;
        stop();
      }
    });
    current.ev.on('connection.update', update => {
      if (current !== socket || shutdown.signal.aborted) return;
      if (update.connection === 'open') {
        connected = true;
        active = null;
        qr = null;
        qrUpdate++;
        retryCount = 0;
        pollImmediately = true;
        return;
      }
      if (update.connection === 'close') {
        endSocket();
        const reason = update.lastDisconnect?.error?.output?.statusCode;
        if (terminal.has(reason)) {
          // Keep the authentication volume intact when the provider revokes the session.
          active = null;
          retryBlocked = true;
          pollImmediately = true;
        } else {
          scheduleRetry(reason);
        }
        return;
      }
      if (update.qr && active && Date.now() < active.until) {
        const sequence = ++qrUpdate;
        const id = active.id;
        const expiresAt = Math.min(Date.now() + qrLifetimeMs, active.until);
        void QRCode.toDataURL(update.qr, { type: 'image/png', width: 320, margin: 3 }).then(base64 => {
          if (current === socket && sequence === qrUpdate && !connected && active?.id === id && Date.now() < expiresAt) {
            qr = { id, base64, expiresAt };
          }
        }).catch(() => {});
      }
    });
  }

  function endPair() {
    active = null;
    qr = null;
    if (!hasSession() && !connected) endSocket();
  }

  function updatePair(request) {
    const id = request.request_id;
    const expires = typeof request.pair_until === 'string' ? Date.parse(request.pair_until) : NaN;
    const now = Date.now();
    if (connected || typeof id !== 'string' || !/^[A-Za-z0-9_-]{22}$/.test(id) || !(expires > now)) {
      if (active) endPair();
      return;
    }
    if (active?.id === id) {
      active.until = Math.min(active.until, expires);
      return;
    }
    if (id === lastPairID) return;
    if (active) endPair();
    auth.rememberPairID(id);
    lastPairID = id;
    active = { id, until: Math.min(expires, now + pairingWindowMs) };
    retryBlocked = false;
    retryAt = 0;
    retryCount = 0;
  }

  function tick() {
    const now = Date.now();
    if (active && active.until <= now) endPair();
    if (qr && qr.expiresAt <= now) qr = null;
    if (!socket && !retryBlocked && now >= retryAt && (hasSession() || active)) {
      try {
        startSocket();
      } catch {
        scheduleRetry();
      }
    }
  }

  function relayBody() {
    if (connected) return { state: 'open' };
    if (!active) return { state: socket ? 'connecting' : 'close' };
    const body = { state: 'connecting', request_id: active.id };
    if (qr?.id === active.id && qr.expiresAt > Date.now()) {
      body.qr = qr.base64;
      body.qr_expires_at = new Date(qr.expiresAt).toISOString();
    }
    return body;
  }

  let relayConfirmed = false;
  console.log('Conector local da Central Hirayama pronto.');
  try {
    while (!shutdown.signal.aborted) {
      tick();
      if (pollImmediately || Date.now() >= pollAt) {
        pollImmediately = false;
        let reply;
        try {
          reply = await relay(token, relayBody(), shutdown.signal);
          failedPoll = false;
          if (!relayConfirmed) {
            relayConfirmed = true;
            console.log('Comunicação com a Central confirmada.');
          }
        } catch {
          if (!failedPoll && !shutdown.signal.aborted) console.error('Não foi possível consultar a Central de Suporte.');
          failedPoll = true;
        }
        if (reply && !shutdown.signal.aborted) updatePair(reply);
        pollAt = Date.now() + (active ? 2_000 : 12_000);
      }
      if (!shutdown.signal.aborted) {
        await delay(500, undefined, { signal: shutdown.signal }).catch(error => {
          if (error.name !== 'AbortError') throw error;
        });
      }
    }
  } finally {
    endSocket();
    auth.close();
    process.off('SIGINT', stop);
    process.off('SIGTERM', stop);
  }
}

main().catch(() => {
  console.error('Não foi possível iniciar o conector local da Central Hirayama.');
  process.exitCode = 1;
});
