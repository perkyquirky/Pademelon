<p align="center">
  <a href="../../README.md">English</a> ·
  <a href="README.zh-Hans.md">简体中文</a> ·
  <a href="README.ja.md">日本語</a> ·
  <a href="README.ko.md">한국어</a> ·
  <a href="README.hi.md">हिन्दी</a> ·
  <a href="README.fr.md">Français</a> ·
  <b>Deutsch</b> ·
  <a href="README.es.md">Español</a> ·
  <a href="README.it.md">Italiano</a> ·
  <a href="README.ru.md">Русский</a> ·
  <a href="README.pt-BR.md">Português (Brasil)</a> ·
  <a href="README.pl.md">Polski</a> ·
  <a href="README.ar.md">العربية</a>
</p>

# Pademelon

> Diese Seite ist ein maschineller Übersetzungsentwurf und wurde noch nicht von Muttersprachlern geprüft. Bei Abweichungen gilt die [englische Version](../../README.md). [Verbesserungen](../../CONTRIBUTING.md) sind willkommen.

[Website](https://perkyquirky.github.io/Pademelon/) · [Demo mit Beispieldaten](https://perkyquirky.github.io/Pademelon/demo/)

## Was ist Pademelon?

Ich entwickle Pademelon, um die Arbeit mit virtuellen libvirt/KVM-Maschinen unter TrueNAS Scale zu verbessern. Derzeit lassen die Funktionen von TrueNAS viel zu wünschen übrig.

Ich möchte höchstens 5 VMs betreiben. Deshalb mag ich es, einfach das zu nutzen, was schon da ist, statt TrueNAS in etwas wie Proxmox zu virtualisieren. Aber deswegen muss die Virtualisierung in TrueNAS nicht schlecht sein, vor allem, wenn wir die QEMU-Gast-Agenten nutzen können.

![Pademelon](../../images/Screenshot.png)

## Was ist ein Pademelon?

Ein Pademelon (Filander) ähnelt einem Känguru oder Wallaby. Es ist ein Beuteltier aus Australien. Pademelons sind meist klein, ähnlich wie ein Quokka. Sie sind jedoch eine Gruppe von Kängurus, während das Quokka die einzige Art seiner Gattung ist.

## Warum der Name Pademelon?

Beuteltiere tragen ihre Jungen in einem Beutel. Das erinnert mich an einen Hypervisor, in dem eine VM läuft.

Außerdem sind sie niedlich.

## Funktionen

Getestet mit Gästen unter Windows Server 2022 und Ubuntu Server 24.04 auf TrueNAS Scale 25.10.

### Überwachung
- Liste der laufenden und gestoppten VMs, live aktualisiert
- Hostname, Betriebssystem und Kernel (Linux) oder Build (Windows)
- CPU-Konfiguration und -Auslastung
- Speicherauslastung
- IP-Adressen und Namen der Netzwerkkarten
- Laufwerkspartitionen und Belegung, mit dem Hinweis „Datenträger voll“ ab 90 %
- Datenträger- und Netzwerkdurchsatz
- Erkennung und Version des Gast-Agents
- Abweichung der Uhr, mit einer Schaltfläche zum Synchronisieren
- Angemeldete Gastbenutzer, mit Warnungen vor dem Herunterfahren, Neustarten, harten Ausschalten und Wiederherstellen
- Anzeige des XML-Rohtexts
- Schaltfläche zum manuellen Aktualisieren

### Ein- und Ausschalten
- Starten, herunterfahren, neu starten, hart ausschalten, pausieren und fortsetzen
- Gast-Betriebssystem neu starten (die VM läuft weiter)
- Alle VMs herunterfahren

### VMs erstellen und bearbeiten
- Erstellungsassistent mit allen VM-Optionen von TrueNAS
- Eine VM aus einem ISO oder einem Datenträger-Image erstellen
- Klonen, mit einem Namen für jeden neuen Datenträger
- Löschen, auf Wunsch mit den Datenträgern
- Einstellungen und Geräte bearbeiten: CD-ROM, Datenträger, Netzwerkkarte, VNC- oder SPICE-Konsole
- Einer VM einen Datenträger aus einem Datenträger-Image hinzufügen
- Den zvol eines Datenträgers samt Snapshots und Aufgaben in ein anderes Dataset oder einen anderen Pool verschieben

### Images
- Vom Computer hochladen und von einer URL herunterladen
- Formate: `.iso`, `.img`, `.raw`, `.qcow2`, `.qed`, `.vmdk`, `.vhdx`, `.vdi`
- Automatisches Entpacken von `.xz`- und `.gz`-Downloads
- Optionale SHA-256-Prüfung

### Snapshots und Aufgaben
- Liste der ZFS-Snapshots für jede VM
- Snapshots mit eingefrorenem Dateisystem des Gasts
- Wiederherstellen und löschen
- Geplante Snapshot-Aufgaben, mit oder ohne Einfrieren des Gasts
- Übersicht der Replikationsaufgaben
- Zeitplan-Editor mit Kalender und den nächsten Ausführungen

### Gastwerkzeuge
- Passwort eines Gastbenutzers zurücksetzen
- SSH-Schlüssel hinzufügen
- Datenträger trimmen, auf Wunsch oder nach Zeitplan

### Konsole
- VNC-Konsole im Browser (noVNC), kein Zugriff auf die TrueNAS-Weboberfläche nötig
- Qualitätseinstellung für ausgelastete VMs, automatische Wiederverbindung nach einem Abbruch
- Text als Tastendrücke in die VM einfügen, mit 23 Tastaturlayouts

### Oberfläche
- 13 Sprachen: English, Español, Français, Deutsch, Português (Brasil), Italiano, Русский, Polski, हिन्दी, 简体中文, 日本語, 한국어, العربية
- Barrierefreiheit: Tastaturbedienung, Beschriftungen für Screenreader, hoher Kontrast und reduzierte Bewegung
- 15 Farbdesigns, hell und dunkel
- Mobile Ansicht
- Login-Token

## Was du brauchst

- Einen TrueNAS-API-Schlüssel mit `FULL_ADMIN`
- Ein Login-Token, das du selbst festlegst

Ohne sie zeigt Pademelon nur an, was du einstellen musst. Details: [documentation/access.md](../access.md).

## Erste Schritte

Pademelon braucht den QEMU-Gast-Agent in deinen VMs. An den TrueNAS-Einstellungen musst du nichts ändern.

1. Installiere den Gast-Agent in jeder VM.
2. Kopiere die [Compose-Datei](../../docker-compose.yaml) und stelle sie auf dem NAS bereit. Trage deinen API-Schlüssel und dein Login-Token ein. Alle Optionen: [docker-compose-examples.yaml](../../docker-compose-examples.yaml).
3. Öffne `http://<your-nas>:8088`.

Schritt-für-Schritt-Anleitung: [documentation/setup.md](../setup.md).

Pademelon ist für ein Heimnetzwerk gedacht. Mach es nicht aus dem Internet erreichbar.

## Dokumentation

Alle Seiten (auf Englisch): [documentation/README.md](../README.md).
