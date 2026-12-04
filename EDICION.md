# Edición de QUIZES

Las operaciones de escritura requieren QUIZES_WRITE_TOKEN. Configura una clave aleatoria en el .env privado de QUIZES y ejecuta docker compose up -d --build. El navegador pide la clave al editar y la retiene en memoria hasta cerrar o recargar la página. Sin clave configurada, la biblioteca queda en modo de lectura. Los archivos actuales y las rutas de la API se conservan. Usa HTTPS en LAN o el túnel de Tailscale para enviar la clave.
