# Despliegue en Homelab

Actualiza con `git pull --ff-only origin main`. Arranca primero Homelab para crear la red homelab_quizes. Desde este repositorio crea `data` si es una instalación nueva, o usa la ruta de biblioteca existente mediante QUIZES_DATA_DIR. Guarda una copia de la biblioteca antes de actualizar.

La rama main usa Go 1.25 y requiere QUIZES_WRITE_TOKEN para editar. Guarda una clave aleatoria en el .env privado. Sin clave, la biblioteca queda en modo lectura. El navegador pide la clave cuando editas. Ejecuta `docker compose config --quiet` y `docker compose up -d --build`. Abre la biblioteca desde Homelab, prueba una sesión de estudio y comprueba la edición con una carpeta de prueba.
