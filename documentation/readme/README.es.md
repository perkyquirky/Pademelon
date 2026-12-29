<p align="center">
  <a href="../../README.md">English</a> ·
  <a href="README.zh-Hans.md">简体中文</a> ·
  <a href="README.ja.md">日本語</a> ·
  <a href="README.ko.md">한국어</a> ·
  <a href="README.hi.md">हिन्दी</a> ·
  <a href="README.fr.md">Français</a> ·
  <a href="README.de.md">Deutsch</a> ·
  <b>Español</b> ·
  <a href="README.it.md">Italiano</a> ·
  <a href="README.ru.md">Русский</a> ·
  <a href="README.pt-BR.md">Português (Brasil)</a> ·
  <a href="README.pl.md">Polski</a> ·
  <a href="README.ar.md">العربية</a>
</p>

# Pademelon

> Esta página es un borrador de traducción automática y aún no la ha revisado una persona nativa. Si hay diferencias, prevalece la [versión en inglés](../../README.md). Las [mejoras](../../CONTRIBUTING.md) son bienvenidas.

[Sitio web](https://perkyquirky.github.io/Pademelon/) · [Demo con datos de ejemplo](https://perkyquirky.github.io/Pademelon/demo/)

## ¿Qué es Pademelon?

Desarrollo Pademelon para mejorar la experiencia con las máquinas virtuales libvirt/KVM de TrueNAS Scale. Ahora mismo, las funciones de TrueNAS dejan mucho que desear.

Solo quiero ejecutar 5 VM como máximo, así que me gusta la sencillez de usar lo que ya existe, en lugar de virtualizar TrueNAS en algo como Proxmox. Pero eso no significa que la virtualización en TrueNAS tenga que ser mala, sobre todo cuando podemos aprovechar los agentes de invitado de QEMU.

![Pademelon](../../images/Screenshot.png)

## ¿Qué es un pademelon?

Un pademelon se parece a un canguro o a un ualabí. Es un marsupial originario de Australia. Suele ser pequeño, parecido a un quokka. Sin embargo, los pademelones son un grupo de macrópodos, mientras que el quokka es la única especie de su género.

## ¿Por qué el nombre Pademelon?

Los marsupiales llevan a sus crías en una bolsa, lo que me recuerda a un hipervisor con una VM dentro.

Además, son adorables.

## Funciones

Probado con invitados Windows Server 2022 y Ubuntu Server 24.04 en TrueNAS Scale 25.10.

### Supervisión
- Lista de VM en ejecución y detenidas, actualizada en directo
- Nombre de host, SO y kernel (Linux) o compilación del SO (Windows)
- Configuración y uso de la CPU
- Uso de memoria
- Direcciones IP y nombres de las tarjetas de red
- Particiones y uso de las unidades, con un aviso de «disco lleno» al 90 %
- Rendimiento de disco y de red
- Detección y versión del agente del invitado
- Desfase del reloj, con un botón para sincronizarlo
- Usuarios con sesión iniciada en el invitado, con avisos antes de apagar, reiniciar, forzar el apagado y restaurar
- Visor del XML original
- Botón de actualización manual

### Encendido
- Iniciar, apagar, reiniciar, forzar el apagado, pausar y reanudar
- Reiniciar el SO invitado (sin detener la VM)
- Apagar todas las VM

### Creación y edición de VM
- Asistente de creación con todas las opciones de VM de TrueNAS
- Crear una VM a partir de una ISO o de una imagen de disco
- Clonar, con un nombre para cada disco nuevo
- Eliminar, con sus discos si lo deseas
- Editar ajustes y dispositivos: CD-ROM, disco, tarjeta de red, consola VNC o SPICE
- Añadir a una VM un disco a partir de una imagen de disco
- Mover el zvol de un disco a otro dataset o pool, con sus instantáneas y tareas

### Imágenes
- Subir desde tu ordenador y descargar desde una URL
- Formatos: `.iso`, `.img`, `.raw`, `.qcow2`, `.qed`, `.vmdk`, `.vhdx`, `.vdi`
- Descompresión automática de las descargas `.xz` y `.gz`
- Comprobación SHA-256 opcional

### Instantáneas y tareas
- Lista de instantáneas ZFS de cada VM
- Instantáneas con congelación del sistema de archivos del invitado
- Restaurar y eliminar
- Tareas de instantáneas programadas, con o sin congelación del invitado
- Resumen de las tareas de replicación
- Editor de programación con calendario y próximas ejecuciones

### Herramientas del invitado
- Restablecer una contraseña del invitado
- Añadir una clave SSH
- Trim de discos, a petición o programado

### Consola
- Consola VNC en el navegador (noVNC), sin necesidad de acceder a la web de TrueNAS
- Ajuste de calidad para VM con mucha carga, reconexión automática tras un corte
- Pegar texto en la VM como pulsaciones de teclas, con 23 distribuciones de teclado

### Interfaz
- 13 idiomas: English, Español, Français, Deutsch, Português (Brasil), Italiano, Русский, Polski, हिन्दी, 简体中文, 日本語, 한국어, العربية
- Accesibilidad: uso con teclado, etiquetas para lectores de pantalla, alto contraste y movimiento reducido
- 15 temas de color, claros y oscuros
- Diseño para móviles
- Token de acceso

## Qué necesitas

- Una clave API de TrueNAS con `FULL_ADMIN`
- Un token de acceso elegido por ti

Sin ellos, Pademelon solo te indica qué debes configurar. Detalles: [documentation/access.md](../access.md).

## Primeros pasos

Pademelon necesita el agente de invitado de QEMU en tus VM. No tienes que cambiar ningún ajuste de TrueNAS.

1. Instala el agente del invitado en cada VM.
2. Copia el [archivo compose](../../docker-compose.yaml) y despliégalo en el NAS. Indica tu clave API y tu token de acceso. Todas las opciones: [docker-compose-examples.yaml](../../docker-compose-examples.yaml).
3. Abre `http://<your-nas>:8088`.

Guía paso a paso: [documentation/setup.md](../setup.md).

Pademelon está pensado para una red local doméstica. No lo expongas a Internet.

## Documentación

Todas las páginas (en inglés): [documentation/README.md](../README.md).
