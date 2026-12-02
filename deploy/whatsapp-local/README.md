# Conector local do WhatsApp da Hirayama

O conector Docker roda no computador da Hirayama. O QR e o formulário de envio individual ficam em **Configurações → WhatsApp** da Central de Suporte. O conector usa Baileys 7.0.0 e guarda a sessão do dispositivo vinculado no volume `hirayama-whatsapp-local-session`. O envio usa essa mesma sessão. O conector não importa o histórico de mensagens.

## Iniciar o conector

Configure `HIRAYAMA_WHATSAPP_CONNECTOR_KEY_FILE` com o caminho absoluto de um arquivo protegido e fora do Git. O arquivo deve conter a mesma chave aleatória de 32 bytes configurada no ambiente privado da Central, representada por 64 caracteres hexadecimais e sem BOM.

Na pasta deste arquivo, execute `docker compose up -d --build`. O contêiner não publica portas. A comunicação parte do conector para a [Central Hirayama](https://hirayama-suporte.vercel.app/), por HTTPS, no caminho fixo `/api/v2/integrations/whatsapp/connector`. O conector consulta a Central a cada 12 segundos em espera e a cada dois segundos durante o pareamento, sempre com chave no cabeçalho.

## Conectar o telefone

Na Central, entre com a conta autorizada, abra **Configurações → WhatsApp** e clique em **Gerar QR Code**. No telefone, abra o WhatsApp, entre em **Dispositivos conectados** e escaneie o QR. O pedido dura até dois minutos. Cada QR fica disponível por no máximo 45 segundos e só é enviado ao servidor dentro da janela ativa.

Para encerrar o conector e conservar a sessão, execute `docker compose stop`. Se o vínculo for revogado pelo WhatsApp, o conector interrompe a reconexão automática e mantém o volume para verificação.

## Enviar uma mensagem

Com o WhatsApp conectado, abra **Configurações → WhatsApp** na conta autorizada. Informe o número com código do país e DDD, digite a mensagem e confira o destino antes de enviar. Mantenha o Docker rodando até a confirmação.

O aceite do WhatsApp confirma que o servidor recebeu o envio. A confirmação de leitura ocorre na conversa do WhatsApp. Se o envio ficar sem confirmação, confira a conversa antes de repetir para evitar uma mensagem duplicada.
