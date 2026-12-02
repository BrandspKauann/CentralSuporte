# Pareamento local do WhatsApp da Hirayama

O conector Docker roda no computador da Hirayama. O QR aparece na tela **Configurações → WhatsApp** da Central de Suporte. O conector usa Baileys 7.0.0 e mantém a autenticação do dispositivo vinculado no volume `hirayama-whatsapp-local-session`, junto ao identificador do último pedido atendido. A aplicação não registra conversas, contatos ou grupos, não chama rotas de envio e não importa histórico.

## Iniciar o conector

Configure `HIRAYAMA_WHATSAPP_CONNECTOR_KEY_FILE` com o caminho absoluto de um arquivo protegido e fora do Git. O arquivo deve conter a mesma chave aleatória de 32 bytes configurada no ambiente privado da Central, representada por 64 caracteres hexadecimais e sem BOM.

Na pasta deste arquivo, execute `docker compose up -d --build`. O contêiner não publica portas. A comunicação parte do conector para a [Central Hirayama](https://hirayama-suporte.vercel.app/), por HTTPS, no caminho fixo `/api/v2/integrations/whatsapp/connector`. O conector consulta a Central a cada 12 segundos em espera e a cada dois segundos durante o pareamento, sempre com chave no cabeçalho.

## Conectar o telefone

Na Central, entre com a conta autorizada, abra **Configurações → WhatsApp** e clique em **Gerar QR Code**. No telefone, abra o WhatsApp, entre em **Dispositivos conectados** e escaneie o QR. O pedido dura até dois minutos. Cada QR fica disponível por no máximo 45 segundos e só é enviado ao servidor dentro da janela ativa.

Para encerrar o conector e conservar a sessão, execute `docker compose stop`. Se o vínculo for revogado pelo WhatsApp, o conector interrompe a reconexão automática e mantém o volume para verificação.
