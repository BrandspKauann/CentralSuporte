import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import test from 'node:test';

import { sendDirectMessage } from './outbound.mjs';

const job = { phone: '5511999990002', text: 'Mensagem simulada' };
const jid = `${job.phone}@s.whatsapp.net`;
const messageId = 'provider-id';
const messageAck = 'CB:ack,class:message';

function setup() {
  const connection = new AbortController();
  const ws = Object.assign(new EventEmitter(), { isOpen: true });
  const socket = {
    ws,
    async onWhatsApp(phone) {
      assert.equal(phone, job.phone);
      return [{ jid, exists: true }];
    },
    async sendMessage() {
      assert.fail('Envio inesperado');
    },
  };
  const options = { signal: connection.signal, createMessageId: () => messageId };
  return { connection, socket, ws, options };
}

test('confirma apenas a resposta do servidor para o identificador enviado', async () => {
  const { socket, ws, options } = setup();
  const calls = [];
  socket.sendMessage = async (...args) => {
    calls.push(args);
    ws.emit(messageAck, { attrs: { id: 'outro-id', error: '463' } });
    ws.emit(messageAck, { attrs: { id: messageId } });
    return { key: { id: messageId } };
  };

  assert.equal(await sendDirectMessage(socket, job, options), 'accepted');
  assert.deepEqual(calls, [[jid, { text: job.text, linkPreview: null }, { messageId }]]);
  assert.equal(ws.listenerCount(messageAck), 0);
});

test('retorno local de sendMessage não confirma recebimento pelo servidor', async () => {
  const { connection, socket, ws, options } = setup();
  let calls = 0;
  socket.sendMessage = async () => {
    calls++;
    setImmediate(() => connection.abort());
    return { key: { id: messageId } };
  };

  assert.equal(await sendDirectMessage(socket, job, options), 'uncertain');
  assert.equal(calls, 1);
  assert.equal(ws.listenerCount(messageAck), 0);
});

test('recusa do servidor é definitiva', async () => {
  const { socket, ws, options } = setup();
  socket.sendMessage = async () => {
    ws.emit(messageAck, { attrs: { id: messageId, error: '463' } });
  };
  assert.equal(await sendDirectMessage(socket, job, options), 'rejected');
  assert.equal(ws.listenerCount(messageAck), 0);
});

test('rejeita contato ausente, divergente ou com resultado ambíguo', async () => {
  const { socket, options } = setup();
  for (const matches of [
    [],
    [{ jid, exists: false }],
    [{ jid: '5511999990003@s.whatsapp.net', exists: true }],
    [{ jid, exists: true }, { jid, exists: true }],
  ]) {
    socket.onWhatsApp = async () => matches;
    assert.equal(await sendDirectMessage(socket, job, options), 'rejected');
  }
});

test('a troca da conexão durante a consulta não envia pela sessão anterior', async () => {
  const { socket, connection, options } = setup();
  socket.onWhatsApp = async () => {
    connection.abort();
    return [{ jid, exists: true }];
  };
  assert.equal(await sendDirectMessage(socket, job, options), 'rejected');
});

test('erro de transporte após iniciar o envio permanece incerto', async () => {
  const { socket, ws, options } = setup();
  let calls = 0;
  socket.sendMessage = async () => {
    calls++;
    throw new Error('Conexão interrompida após enfileirar a mensagem');
  };
  assert.equal(await sendDirectMessage(socket, job, options), 'uncertain');
  assert.equal(calls, 1);
  assert.equal(ws.listenerCount(messageAck), 0);
});
