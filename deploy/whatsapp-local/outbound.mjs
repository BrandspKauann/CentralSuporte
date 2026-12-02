const phoneNumber = /^[1-9]\d{7,14}$/;
const messageAck = 'CB:ack,class:message';
const acknowledgmentTimeoutMs = 25_000;

async function lookupRecipient(socket, phone, signal) {
  const expected = `${phone}@s.whatsapp.net`;
  let cancel;
  try {
    const stopped = new Promise(resolve => {
      cancel = () => resolve(null);
      signal.addEventListener('abort', cancel, { once: true });
    });
    const matches = await Promise.race([socket.onWhatsApp(phone), stopped]);
    return matches?.length === 1 && matches[0]?.exists === true && matches[0]?.jid === expected
      ? expected : null;
  } finally {
    signal.removeEventListener('abort', cancel);
  }
}

export async function sendDirectMessage(socket, job, { signal, createMessageId }) {
  if (!socket?.ws.isOpen || signal.aborted || typeof job.phone !== 'string' ||
      !phoneNumber.test(job.phone) || typeof job.text !== 'string' || !job.text.trim() ||
      [...job.text].length > 2000) {
    return 'rejected';
  }
  const recipient = await lookupRecipient(socket, job.phone, signal).catch(() => null);
  if (!recipient || signal.aborted || !socket.ws.isOpen) return 'rejected';

  const id = createMessageId(socket);
  const timeout = AbortSignal.timeout(acknowledgmentTimeoutMs);
  const delivery = AbortSignal.any([signal, timeout]);
  const result = await new Promise(resolve => {
    function finish(state) {
      socket.ws.off(messageAck, acknowledge);
      delivery.removeEventListener('abort', cancel);
      resolve(state);
    }
    function acknowledge(node) {
      if (node.attrs?.id === id) finish(node.attrs.error ? 'rejected' : 'accepted');
    }
    function cancel() {
      finish('uncertain');
    }

    socket.ws.on(messageAck, acknowledge);
    delivery.addEventListener('abort', cancel, { once: true });
    try {
      // Suppress previews so the worker never fetches a URL from the message.
      void socket.sendMessage(recipient, { text: job.text, linkPreview: null }, {
        messageId: id,
      }).catch(cancel);
    } catch {
      cancel();
    }
  });
  if (timeout.aborted && !signal.aborted) {
    socket.end(new Error('WhatsApp acknowledgment timed out'));
  }
  return result;
}
