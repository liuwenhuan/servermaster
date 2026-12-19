# ServerMaster

**Una aplicación de escritorio gratuita y de código abierto para monitorizar y mantener todos tus VPS desde una sola ventana, con los datos solo en tu propio equipo.**

[English](README.md) | [简体中文](README.zh-CN.md) | [繁體中文](README.zh-TW.md) | Español | [Português](README.pt.md) | [Русский](README.ru.md)

ServerMaster se conecta a tus servidores por SSH y no requiere instalar nada previamente en ellos. La lista de servidores, los costes y la configuración se guardan en tu equipo; las contraseñas de acceso, las frases de contraseña de las claves privadas y las API Key de los modelos se guardan únicamente en el llavero del sistema. Es compatible con Windows x64, macOS (Intel y Apple Silicon), Linux (deb, rpm, AppImage) y Android. La interfaz de la aplicación está disponible en chino y en inglés; las etiquetas de pantalla que se citan a continuación son las de la interfaz en inglés.

![Resumen de servidores, con la ruta de retorno de las tres operadoras en las tarjetas](docs/screenshots/overview-net.png)

## Funciones

- **Resumen de servidores**: vista de tarjetas y vista de lista, con CPU, memoria, disco, tráfico, velocidad de red y tiempo en línea; lo que supera el umbral se marca como "Needs attention" (requiere atención) y arriba se resume "N items need attention"; se puede agrupar por nombre, país o proveedor y reordenar arrastrando.
- **Ruta de retorno de las tres operadoras**: muestra de forma opcional en la tarjeta la ruta de retorno hacia China Telecom, China Unicom y China Mobile, además de la evolución de la latencia y la pérdida de paquetes (desactivada por defecto; se pide tu consentimiento antes de activarla).
- **Terminal SSH**: integrada en la ventana principal, con reconexión automática si se pierde la red y tmux opcional para conservar la sesión; se puede sacar a una ventana independiente, donde se usan pestañas.
- **Transferencia de archivos**: ventana de dos paneles para subir, descargar y copiar entre tu equipo y un servidor, o entre servidores, con cola de transferencias y verificación de tamaño y SHA-256.
- **Ejecución en lote y plantillas de comandos**: ejecuta comandos en uno o varios servidores a la vez, con confirmación según el nivel (solo lectura, riesgo medio, alto riesgo); incluye comandos para actualizar el sistema, instalar software, limpiar registros, ver el disco y más, y también puedes escribir los tuyos.
- **Pruebas de red**: latencia y pérdida de paquetes, ruta de retorno, prueba de ancho de banda, benchmark de rendimiento, desbloqueo de streaming y detección de pureza de IP.
- **Asistente de IA**: consulta el estado, diagnostica problemas y procesa en lote con lenguaje natural; las operaciones que modifican algo te piden confirmación primero; la información sensible se sustituye en tu equipo por marcadores de posición y no se envía al modelo.
- **Costes y renovaciones**: registra precio, ciclo, fecha de vencimiento y cuota de tráfico, envía notificaciones del sistema al vencer o al superar el tráfico, y convierte automáticamente entre varias monedas.
- **Servicio de monitorización del servidor (opcional)**: instala en el servidor un registrador ligero que conserva el tráfico, las interrupciones de red y los cambios de ruta mientras la aplicación está cerrada.
- **Y más**: servidores de salto y proxies (SOCKS5, HTTP), importación desde ~/.ssh/config, exportación e importación cifradas de la configuración, modos de visualización y de gestión, apariencia clara, oscura y Liquid Glass, plugins, acceso por MCP y línea de comandos, e interfaz para móvil.

![Terminal SSH](docs/screenshots/term.png)

![Transferencia de archivos en dos paneles](docs/screenshots/files.png)

![Pruebas de red](docs/screenshots/tests.png)

## Instalación

Descarga el instalador de tu sistema en la página de versiones: <https://github.com/liuwenhuan/servermaster/releases>

| Sistema | Instalador |
|---|---|
| Windows x64 | Instalador, o ServerMaster.exe sin instalación |
| macOS Intel / Apple Silicon | dmg (elige según el tipo de chip) |
| Linux deb | `sudo apt install ./servermaster_<version>_amd64.deb` |
| Linux rpm | `sudo dnf install ./servermaster-<version>-1.x86_64.rpm` |
| Linux AppImage | `chmod +x ServerMaster*.AppImage && ./ServerMaster*.AppImage` |
| Android | apk |

## Inicio rápido

1. Instala y abre ServerMaster.
2. Pulsa "Add server" (Ctrl N) en la barra de herramientas y rellena el nombre, el host, el puerto, el usuario y el método de acceso (contraseña, clave privada o ssh-agent).
3. Pulsa "Test connection"; si funciona, pulsa "Save" y el servidor aparecerá en el resumen.
4. Pulsa el botón de terminal de la tarjeta para abrir el terminal SSH, o "More actions" para ver los detalles.
5. En "Settings › AI assistant" añade un modelo compatible con la interfaz de OpenAI (un servicio en la nube o un Ollama local) y ya podrás preguntar "¿qué servidores requieren atención ahora?".

## Límites de seguridad del asistente de IA

![Tarjeta de confirmación antes de que el asistente actualice en lote](docs/screenshots/ai-confirm.png)

- Cada acción tiene un nivel de riesgo: solo lectura, riesgo medio (añadir o modificar) y alto riesgo (eliminar, sobrescribir, cambiar credenciales). En cada conversación puedes elegir entre tres niveles de ejecución automática: confirmar todo, solo lectura automática o también riesgo medio; el alto riesgo siempre te lo pregunta y requiere una segunda confirmación.
- Lo que se envía a un modelo en la nube se anonimiza antes en tu equipo: las IP de los servidores, los nombres de host, los usuarios, las contraseñas, las claves privadas y los tokens se sustituyen por marcadores de posición, y solo se restauran en tu equipo en el momento de enviar el comando al servidor. Con un modelo local (como Ollama) no se anonimiza, y los datos no salen de tu equipo.
- Cuando el asistente necesita una contraseña, la aplicación muestra un cuadro de entrada y al modelo solo le da un marcador de posición; el valor real no se envía al modelo ni queda en el historial de la conversación.
- El asistente no puede modificar la política de aprobación, los tokens de acceso ni el interruptor de MCP, no puede ver ninguna contraseña, clave ni token, y tampoco puede leer archivos protegidos como claves o credenciales.
- El acceso opcional por MCP y por línea de comandos está desactivado por defecto: debes activarlo y crear un token de acceso, y también pasa por la clasificación de riesgo y la confirmación.

## Compilar desde el código fuente

Se necesita la cadena de herramientas de Go. Solo se mantiene `app-mygo/`.

```bash
cd app-mygo
go vet ./... && go test ./...
go tool mygo build        # el resultado queda en build/<sistema>-<arquitectura>/servermaster
```

## Estructura del repositorio

| Ruta | Contenido |
|---|---|
| `app-mygo/` | La aplicación (Go + mygo GUI): interfaz, registro de acciones, SSH, monitorización, asistente, etc. |
| `shared/` | Reglas, datos de prueba, tokens de diseño y plantillas de comandos incluidas |
| `website/` | Sitio web del proyecto y fuentes del manual multilingüe |
| `docs/` | Documentación y capturas de pantalla |

Para las instrucciones de uso, consulta el manual en línea; sus fuentes también están en el directorio `website/`.

## Contribuir

Los Issues y Pull Requests son bienvenidos en <https://github.com/liuwenhuan/servermaster>. Las funciones nuevas deben registrarse como "acciones" en `app-mygo/internal/actions`, de modo que el asistente, MCP y la línea de comandos las admitan automáticamente.
