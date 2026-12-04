# Despliegue en Homelab

Arranca primero Homelab para crear la red homelab_quizes. Desde este repositorio crea `data` si es una instalación nueva, o usa la ruta de biblioteca existente mediante QUIZES_DATA_DIR. Guarda una copia de la biblioteca antes de actualizar.

La variante del [PR de confinamiento](https://github.com/Eduu64/QUIZES/pull/2) usa Go 1.25 y requiere QUIZES_WRITE_TOKEN para las operaciones de edición. Cuando despliegues una revisión que incluya ese PR, guarda una clave aleatoria en el .env privado. Sin clave, esa revisión sirve la biblioteca en modo lectura. Ejecuta `docker compose config --quiet` y `docker compose up -d --build`. Abre la biblioteca desde Homelab, prueba una sesión de estudio y comprueba la edición con una carpeta de prueba.
