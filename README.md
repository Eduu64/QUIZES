# QuizBox

App web minimalista para estudiar tests tipo test (oposiciones, exámenes, repaso…) organizados en carpetas. Un único binario en Go de unos 5 MB sin ninguna dependencia externa: el servidor embebe la interfaz, la comprime una sola vez al arrancar y la sirve desde memoria.

Todo tu contenido son archivos normales dentro de una carpeta: subcarpetas y ficheros `.json` legibles con cualquier editor. Hacer una copia de seguridad es copiar esa carpeta.

## Características

- 📁 **Organización en árbol**: carpetas y subcarpetas ilimitadas, con contador de tests por carpeta.
- 📝 **Tests `.json`**: preguntas de una respuesta o de varias correctas, con explicación opcional por pregunta.
- ➕ **Añadir tests** subiendo varios archivos a la vez o pegando un JSON; detecta duplicados y los numera `(2)`, `(3)`…
- ✋ **Arrastrar y soltar**: suelta `.json` desde tu equipo sobre cualquier carpeta, o reordena tests y carpetas dentro de la app.
- ✏️ **Menú «⋯»** en cada carpeta y test: renombrar, mover o borrar.
- 🎲 **Examen aleatorio**: mezcla N preguntas al azar de todos los tests de una carpeta (o de toda la biblioteca). Cada examen es distinto; el servidor las elige por muestreo sin cargar toda la biblioteca en memoria.
- 🔀 **Barajar preguntas y respuestas** (Ajustes): evita memorizar la posición de la respuesta. El orden se mantiene al recargar y cambia al reiniciar.
- 🧮 **Nota sobre 10 con los fallos ya descontados**: por defecto cada 3 fallos restan 1 acierto, como en las oposiciones (configurable a −1/4, −1/2 o sin penalización). Las preguntas en blanco no restan.
- ⌨️ **Atajos de teclado**: `A`–`Z`/`1`–`9` para responder, `←`/`→` para moverse, `Intro` para comprobar.
- 💾 **Exportar e importar el progreso** del navegador para pasarlo a otro equipo, y descarga de cada test en `.json`.
- 🔒 **Modo solo lectura** visible cuando el servidor no tiene clave de edición.
- ✅ **Modo estudio**: corrección inmediata opcional, corregir todo al final, repetir solo las falladas, ver respuesta y explicación de cada pregunta.
- 💾 **Progreso guardado en el navegador** (localStorage): cierras y continúas donde lo dejaste, sin cuentas ni bases de datos.
- 🌓 **Modo claro y oscuro** automáticos según tu sistema, o fijados en Ajustes.
- 📱 **Responsive**: pensada para usar desde el móvil a la vez que en el escritorio.
- ⚡ **Muy ligera**: ~12 MB de RAM en uso, interfaz de ~18 KB comprimida, ETag para no reenviar nada que no cambie.
- 🏠 **Pensada para tu red de confianza**: sin cuentas. Leer y estudiar no pide nada; solo editar la biblioteca pide una clave opcional. Las rutas están blindadas contra `path traversal`, archivos ocultos y enlaces simbólicos.

## Despliegue con Docker

```bash
docker compose up -d --build
```

Dentro de Homelab, abre QUIZES por el puerto 8080 del proxy. El servicio mantiene su red interna.

### Persistencia de los tests

El contenedor lee y escribe en `/data`, respaldado por `./data` del servidor salvo que configures `QUIZES_DATA_DIR`. Docker exige que esa carpeta exista, para detectar rutas equivocadas antes de arrancar con una biblioteca vacía. En una instalación nueva, crea `data` antes de arrancar.

Para comprobar qué carpeta se usa y si Git sigue versionando tests:
    
```sh
docker inspect quizbox --format '{{range .Mounts}}{{if eq .Destination "/data"}}{{println .Source}}{{end}}{{end}}'
git ls-files -- data
git log --all --name-status -- data
```

Para independizar los tests de Git, usa la ruta real mostrada por Docker. Haz una copia verificable antes de cambiar el montaje. Detén QUIZES brevemente si los tests pueden cambiar durante la copia. Por ejemplo, si Docker confirma que el origen es `./data` y la carpeta de destino aún no existe:

```sh
docker compose stop quizbox
mkdir -p "$HOME/homelab-data"
cp -a ./data "$HOME/homelab-data/quizes"
diff -qr ./data "$HOME/homelab-data/quizes"
```

Tras comprobar la copia, fija `QUIZES_DATA_DIR` en el `.env` de QUIZES con la ruta absoluta copiada y ejecuta `docker compose up -d --build quizbox`. Abre la biblioteca para confirmar que sigues viendo los tests. Conserva la carpeta original y la copia independiente hasta comprobarlo.

`.gitignore` evita incorporar datos nuevos. La retirada de tests ya versionados debe hacerse en Git con `git rm --cached` sobre las rutas concretas que se quieran dejar de versionar, después de separar y respaldar los datos. Coordina ese cambio antes de que otro equipo haga pull.

### Sin Docker

Requiere Go 1.25 o superior:

```bash
go build -o quizbox
DATA_DIR=./data ADDR=:8080 ./quizbox
```

## Configuración

| Variable | Por defecto | Descripción |
|---|---|---|
| `DATA_DIR` | `/data` | Carpeta donde viven las carpetas y los tests |
| `ADDR` | `127.0.0.1:8080` (`:8080` en Docker) | Dirección y puerto de escucha. Fuera de Docker solo escucha en este equipo; usa `ADDR=:8080` para abrirlo a la LAN |
| `QUIZES_WRITE_TOKEN` | vacío | Clave para crear, mover o borrar. Vacía = solo lectura |
| `QUIZES_WRITE_TOKEN_FILE` | vacío | Alternativa: ruta a un archivo con la clave (secretos de Docker) |

En el `Dockerfile` se ajustan además `GOGC`, `GOMEMLIMIT` y `GOMAXPROCS` para contener el consumo de memoria, y un `HEALTHCHECK` que usa el propio binario (`quizbox -healthcheck`).

## Seguridad

- CSP estricta: solo se ejecuta el script embebido, autorizado por su hash SHA-256 calculado al arrancar; sin recursos externos.
- Cabeceras `nosniff`, `no-referrer`, `COOP`/`CORP same-origin`, `Permissions-Policy` y `frame-ancestors 'none'`.
- Toda escritura exige la cabecera `X-Quiz-Write-Token` (comparación en tiempo constante), lo que también bloquea CSRF desde otras webs.
- Rutas confinadas con `os.Root`: no se puede salir de la biblioteca, ni tocar archivos ocultos (`.git`, temporales) ni seguir enlaces simbólicos. Un test siempre acaba en `.json` y una carpeta nunca.
- Máximo 4 MB por test, también al leer; los errores internos se registran en el log sin exponer rutas del servidor.
- Contenedor `scratch`, solo lectura, sin capacidades, `no-new-privileges`, límites de memoria y de procesos.

## Formato de un test

```json
{
  "title": "ITA Informática 2025 - Acceso Libre",
  "questions": [
    {
      "q": "¿Capital de España?",
      "options": ["Madrid", "Barcelona", "Sevilla"],
      "answer": 0,
      "explanation": "Opcional: se muestra al corregir o pulsar el ojo"
    },
    {
      "q": "¿Cuáles son números pares?",
      "options": ["2", "3", "4"],
      "answer": [0, 2]
    }
  ]
}
```

- `answer` admite un número (una sola correcta) o una lista (varias correctas). Los índices empiezan en **0**.
- `explanation` es opcional.
- Máximo 4 MB por archivo. El servidor valida el JSON al subirlo (título, mínimo 2 opciones, respuestas dentro de rango).

## Uso diario

1. **Organiza**: botón `+ Carpeta` (por temario, año, bloque…). Los tests pueden vivir en el inicio o dentro de carpetas anidadas.
2. **Añade tests**: botón `Añadir tests` o arrastrando archivos `.json` al árbol.
3. **Estudia**: abre un test, responde y usa `Corregir` al final (o activa «Corrección inmediata»). Con `Repetir falladas` te quedas solo con las preguntas que fallaste o dejaste en blanco.
4. **Mantén**: con «⋯» renombras, mueves o borras; con arrastrar y soltar reordenas en un segundo.

## API

La app se sirve de una API JSON sencilla por si quieres automatizar (scripts, sincronización…):

| Método | Ruta | Acción |
|---|---|---|
| GET | `/api/tree` | Árbol completo de carpetas y tests |
| GET | `/api/quiz?path=…` | Descargar un test |
| PUT | `/api/quiz?path=…` | Crear o sobrescribir un test (JSON validado) |
| DELETE | `/api/quiz?path=…` | Borrar un test |
| POST | `/api/folder?path=…` | Crear una carpeta |
| DELETE | `/api/folder?path=…` | Borrar una carpeta y todo su contenido |
| POST | `/api/move?from=…&to=…` | Renombrar o mover |
| GET | `/api/mix?dir=…&n=…` | N preguntas al azar (1–200) de los tests de una carpeta; cada una indica su test de origen (`src`, `si`) |
| GET | `/api/info` | `{"writable": true/false}` |
| GET | `/healthz` | Comprobación de salud |

Las operaciones de escritura necesitan la cabecera `X-Quiz-Write-Token`.

## Acceso en Homelab

Ejecuta `sh networks.sh` en [Homelab](https://github.com/Eduu64/Homelab) antes de arrancar QuizBox con Docker. El contenedor se conecta a `homelab_quizes` sin publicar puertos en el host. Nginx de Homelab recibe las peticiones en el puerto 8080 y aplica el filtro de la LAN antes de reenviarlas. QuizBox no requiere un proxy de salida.

La aplicación carece de cuentas. Cualquier cliente admitido puede estudiar; modificar la biblioteca exige la clave `QUIZES_WRITE_TOKEN`. Conserva `/data` fuera del repositorio si contiene tests privados y verifica una copia antes de cambiar el montaje.
