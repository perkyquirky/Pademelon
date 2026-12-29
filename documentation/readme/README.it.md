<p align="center">
  <a href="../../README.md">English</a> ·
  <a href="README.zh-Hans.md">简体中文</a> ·
  <a href="README.ja.md">日本語</a> ·
  <a href="README.ko.md">한국어</a> ·
  <a href="README.hi.md">हिन्दी</a> ·
  <a href="README.fr.md">Français</a> ·
  <a href="README.de.md">Deutsch</a> ·
  <a href="README.es.md">Español</a> ·
  <b>Italiano</b> ·
  <a href="README.ru.md">Русский</a> ·
  <a href="README.pt-BR.md">Português (Brasil)</a> ·
  <a href="README.pl.md">Polski</a> ·
  <a href="README.ar.md">العربية</a>
</p>

# Pademelon

> Questa pagina è una bozza di traduzione automatica, non ancora rivista da una persona madrelingua. In caso di differenze vale la [versione inglese](../../README.md). I [miglioramenti](../../CONTRIBUTING.md) sono benvenuti.

[Sito web](https://perkyquirky.github.io/Pademelon/) · [Demo con dati di esempio](https://perkyquirky.github.io/Pademelon/demo/)

## Che cos'è Pademelon?

Sviluppo Pademelon per migliorare l'esperienza con le macchine virtuali libvirt/KVM di TrueNAS Scale. Al momento le funzioni di TrueNAS lasciano molto a desiderare.

Voglio eseguire al massimo 5 VM, quindi mi piace la semplicità di usare ciò che c'è già, invece di virtualizzare TrueNAS in qualcosa come Proxmox. Ma questo non significa che la virtualizzazione in TrueNAS debba essere scadente, soprattutto quando possiamo sfruttare gli agenti guest di QEMU.

![Pademelon](../../images/Screenshot.png)

## Che cos'è un pademelon?

Un pademelon è simile a un canguro o a un wallaby. È un marsupiale originario dell'Australia. In genere è piccolo, simile a un quokka. I pademelon però sono un gruppo di macropodi, mentre il quokka è l'unica specie del suo genere.

## Perché il nome Pademelon?

I marsupiali portano i piccoli in una tasca, e questo mi fa pensare a un hypervisor con una VM in esecuzione al suo interno.

E poi sono adorabili.

## Funzionalità

Testato con ospiti Windows Server 2022 e Ubuntu Server 24.04 su TrueNAS Scale 25.10.

### Monitoraggio
- Elenco delle VM in esecuzione e arrestate, aggiornato in tempo reale
- Nome host, SO e kernel (Linux) o build del SO (Windows)
- Configurazione e utilizzo della CPU
- Utilizzo della memoria
- Indirizzi IP e nomi delle schede di rete
- Partizioni e utilizzo delle unità, con l'avviso «disco pieno» al 90%
- Velocità di trasferimento di dischi e rete
- Rilevamento e versione dell'agente dell'ospite
- Scarto dell'orologio, con un pulsante per sincronizzarlo
- Utenti connessi all'ospite, con avvisi prima di arresto, riavvio, spegnimento forzato e ripristino
- Visualizzatore dell'XML originale
- Pulsante di aggiornamento manuale

### Alimentazione
- Avvia, arresta, riavvia, forza lo spegnimento, metti in pausa e riprendi
- Riavvia il SO ospite (senza arrestare la VM)
- Arresta tutte le VM

### Creazione e modifica delle VM
- Procedura guidata di creazione con tutte le opzioni VM di TrueNAS
- Creazione di una VM da una ISO o da un'immagine disco
- Clonazione, con un nome per ogni nuovo disco
- Eliminazione, se vuoi anche dei dischi
- Modifica di impostazioni e dispositivi: CD-ROM, disco, scheda di rete, console VNC o SPICE
- Aggiunta di un disco a una VM da un'immagine disco
- Spostamento dello zvol di un disco in un altro dataset o pool, con i suoi snapshot e le sue attività

### Immagini
- Caricamento dal computer e download da un URL
- Formati: `.iso`, `.img`, `.raw`, `.qcow2`, `.qed`, `.vmdk`, `.vhdx`, `.vdi`
- Decompressione automatica dei download `.xz` e `.gz`
- Controllo SHA-256 facoltativo

### Snapshot e attività
- Elenco degli snapshot ZFS di ogni VM
- Snapshot con congelamento del file system dell'ospite
- Ripristino ed eliminazione
- Attività di snapshot pianificate, con o senza congelamento dell'ospite
- Panoramica delle attività di replica
- Editor della pianificazione con calendario e prossime esecuzioni

### Strumenti per l'ospite
- Reimpostazione di una password dell'ospite
- Aggiunta di una chiave SSH
- Trim dei dischi, su richiesta o pianificato

### Console
- Console VNC nel browser (noVNC), senza accesso all'interfaccia web di TrueNAS
- Impostazione della qualità per le VM sotto carico, riconnessione automatica dopo un'interruzione
- Incolla del testo nella VM come pressioni di tasti, con 23 layout di tastiera

### Interfaccia
- 13 lingue: English, Español, Français, Deutsch, Português (Brasil), Italiano, Русский, Polski, हिन्दी, 简体中文, 日本語, 한국어, العربية
- Accessibilità: uso da tastiera, etichette per screen reader, contrasto elevato e movimento ridotto
- 15 temi di colore, chiari e scuri
- Layout per dispositivi mobili
- Token di accesso

## Che cosa ti serve

- Una chiave API di TrueNAS con `FULL_ADMIN`
- Un token di accesso scelto da te

Senza questi, Pademelon indica solo che cosa devi impostare. Dettagli: [documentation/access.md](../access.md).

## Per iniziare

Pademelon ha bisogno dell'agente guest di QEMU nelle tue VM. Non devi cambiare nessuna impostazione di TrueNAS.

1. Installa l'agente dell'ospite in ogni VM.
2. Copia il [file compose](../../docker-compose.yaml) e distribuiscilo sul NAS. Inserisci la tua chiave API e il tuo token di accesso. Tutte le opzioni: [docker-compose-examples.yaml](../../docker-compose-examples.yaml).
3. Apri `http://<your-nas>:8088`.

Guida passo passo: [documentation/setup.md](../setup.md).

Pademelon è pensato per una rete locale domestica. Non esporlo a Internet.

## Documentazione

Tutte le pagine (in inglese): [documentation/README.md](../README.md).
