<p align="center">
  <a href="../../README.md">English</a> ·
  <a href="README.zh-Hans.md">简体中文</a> ·
  <a href="README.ja.md">日本語</a> ·
  <a href="README.ko.md">한국어</a> ·
  <a href="README.hi.md">हिन्दी</a> ·
  <b>Français</b> ·
  <a href="README.de.md">Deutsch</a> ·
  <a href="README.es.md">Español</a> ·
  <a href="README.it.md">Italiano</a> ·
  <a href="README.ru.md">Русский</a> ·
  <a href="README.pt-BR.md">Português (Brasil)</a> ·
  <a href="README.pl.md">Polski</a> ·
  <a href="README.ar.md">العربية</a>
</p>

# Pademelon

> Cette page est une traduction automatique provisoire, pas encore relue par une personne de langue maternelle. En cas de différence, la [version anglaise](../../README.md) fait foi. Les [corrections](../../CONTRIBUTING.md) sont les bienvenues.

[Site web](https://perkyquirky.github.io/Pademelon/) · [Démo avec des données d'exemple](https://perkyquirky.github.io/Pademelon/demo/)

## Qu'est-ce que Pademelon ?

Je développe Pademelon pour améliorer l'expérience des machines virtuelles libvirt/KVM de TrueNAS Scale. Pour l'instant, les fonctions de TrueNAS laissent beaucoup à désirer.

Je veux simplement faire tourner 5 VM au maximum. J'aime donc la simplicité d'utiliser ce qui existe déjà, plutôt que de virtualiser TrueNAS dans un outil comme Proxmox. Mais la virtualisation dans TrueNAS n'a pas à être mauvaise pour autant, surtout quand on peut tirer parti des agents invités QEMU.

![Pademelon](../../images/Screenshot.png)

## Qu'est-ce qu'un pademelon ?

Un pademelon ressemble à un kangourou ou à un wallaby. C'est un marsupial originaire d'Australie. Il est généralement petit, un peu comme un quokka. Mais les pademelons forment un groupe de macropodes, alors que le quokka est la seule espèce de son genre.

## Pourquoi le nom Pademelon ?

Les marsupiaux portent leurs petits dans une poche, ce qui me fait penser à un hyperviseur avec une VM à l'intérieur.

Et puis ils sont adorables.

## Fonctionnalités

Testé avec des invités Windows Server 2022 et Ubuntu Server 24.04 sur TrueNAS Scale 25.10.

### Surveillance
- Liste des VM en marche et arrêtées, actualisée en direct
- Nom d'hôte, système et noyau (Linux) ou build du système (Windows)
- Configuration et utilisation du processeur
- Utilisation de la mémoire
- Adresses IP et noms des cartes réseau
- Partitions et utilisation des disques, avec une note « disque plein » à 90 %
- Débit des disques et du réseau
- Détection et version de l'agent invité
- Décalage de l'horloge, avec un bouton de synchronisation
- Utilisateurs connectés à l'invité, avec un avertissement avant l'arrêt, le redémarrage, l'arrêt forcé et la restauration
- Affichage du XML brut
- Bouton d'actualisation manuelle

### Alimentation
- Démarrer, arrêter, redémarrer, forcer l'arrêt, mettre en pause et reprendre
- Redémarrer le système invité (sans arrêter la VM)
- Arrêter toutes les VM

### Création et modification des VM
- Assistant de création avec toutes les options de VM de TrueNAS
- Création d'une VM à partir d'un ISO ou d'une image disque
- Clonage, avec un nom pour chaque nouveau disque
- Suppression, avec les disques si vous le souhaitez
- Modification des réglages et des périphériques : CD-ROM, disque, carte réseau, console VNC ou SPICE
- Ajout d'un disque à une VM à partir d'une image disque
- Déplacement du zvol d'un disque vers un autre dataset ou pool, avec ses instantanés et ses tâches

### Images
- Envoi depuis votre ordinateur et téléchargement depuis une URL
- Formats : `.iso`, `.img`, `.raw`, `.qcow2`, `.qed`, `.vmdk`, `.vhdx`, `.vdi`
- Décompression automatique des téléchargements `.xz` et `.gz`
- Vérification SHA-256 facultative

### Instantanés et tâches
- Liste des instantanés ZFS de chaque VM
- Instantanés avec gel du système de fichiers de l'invité
- Restauration et suppression
- Tâches d'instantanés planifiées, avec ou sans gel de l'invité
- Vue d'ensemble des tâches de réplication
- Éditeur de planification avec un calendrier et les prochaines exécutions

### Outils pour l'invité
- Réinitialisation d'un mot de passe de l'invité
- Ajout d'une clé SSH
- Trim des disques, à la demande ou planifié

### Console
- Console VNC dans le navigateur (noVNC), sans accès à l'interface web de TrueNAS
- Réglage de la qualité pour les VM chargées, reconnexion automatique après une coupure
- Collage de texte dans la VM sous forme de frappes, avec 23 dispositions de clavier

### Interface
- 13 langues : English, Español, Français, Deutsch, Português (Brasil), Italiano, Русский, Polski, हिन्दी, 简体中文, 日本語, 한국어, العربية
- Accessibilité : utilisation au clavier, libellés pour lecteurs d'écran, contraste élevé et animations réduites
- 15 thèmes de couleurs, clairs et sombres
- Affichage mobile
- Jeton de connexion

## Ce qu'il vous faut

- Une clé API TrueNAS avec `FULL_ADMIN`
- Un jeton de connexion que vous choisissez

Sans eux, Pademelon vous indique seulement ce qu'il faut régler. Détails : [documentation/access.md](../access.md).

## Pour commencer

Pademelon a besoin de l'agent invité QEMU dans vos VM. Vous n'avez aucun réglage de TrueNAS à modifier.

1. Installez l'agent invité dans chaque VM.
2. Copiez le [fichier compose](../../docker-compose.yaml) et déployez-le sur le NAS. Donnez-lui votre clé API et votre jeton de connexion. Toutes les options : [docker-compose-examples.yaml](../../docker-compose-examples.yaml).
3. Ouvrez `http://<your-nas>:8088`.

Guide pas à pas : [documentation/setup.md](../setup.md).

Pademelon est prévu pour un réseau local domestique. Ne l'exposez pas à Internet.

## Documentation

Toutes les pages (en anglais) : [documentation/README.md](../README.md).
