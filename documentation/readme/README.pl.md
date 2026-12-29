<p align="center">
  <a href="../../README.md">English</a> ·
  <a href="README.zh-Hans.md">简体中文</a> ·
  <a href="README.ja.md">日本語</a> ·
  <a href="README.ko.md">한국어</a> ·
  <a href="README.hi.md">हिन्दी</a> ·
  <a href="README.fr.md">Français</a> ·
  <a href="README.de.md">Deutsch</a> ·
  <a href="README.es.md">Español</a> ·
  <a href="README.it.md">Italiano</a> ·
  <a href="README.ru.md">Русский</a> ·
  <a href="README.pt-BR.md">Português (Brasil)</a> ·
  <b>Polski</b> ·
  <a href="README.ar.md">العربية</a>
</p>

# Pademelon

> Ta strona to szkic tłumaczenia maszynowego, którego nie sprawdził jeszcze rodzimy użytkownik języka. W razie różnic obowiązuje [wersja angielska](../../README.md). [Poprawki](../../CONTRIBUTING.md) są mile widziane.

[Strona internetowa](https://perkyquirky.github.io/Pademelon/) · [Demo z przykładowymi danymi](https://perkyquirky.github.io/Pademelon/demo/)

## Czym jest Pademelon?

Tworzę Pademelon, aby ulepszyć obsługę maszyn wirtualnych libvirt/KVM w TrueNAS Scale. Obecne funkcje TrueNAS pozostawiają wiele do życzenia.

Chcę uruchamiać najwyżej 5 maszyn wirtualnych, więc cenię prostotę korzystania z tego, co już jest, zamiast wirtualizować TrueNAS w czymś takim jak Proxmox. Nie znaczy to jednak, że wirtualizacja w TrueNAS musi być kiepska, zwłaszcza gdy możemy wykorzystać agenty gościa QEMU.

![Pademelon](../../images/Screenshot.png)

## Czym jest pademelon?

Pademelon przypomina kangura lub walabię. To torbacz pochodzący z Australii. Pademelony są zwykle małe, podobnie jak kuoka. Stanowią jednak grupę kangurowatych, a kuoka jest jedynym gatunkiem w swoim rodzaju.

## Skąd nazwa Pademelon?

Torbacze noszą młode w torbie, co kojarzy mi się z hiperwizorem, w którym działa maszyna wirtualna.

Poza tym są urocze.

## Funkcje

Przetestowano z gośćmi Windows Server 2022 i Ubuntu Server 24.04 w TrueNAS Scale 25.10.

### Monitorowanie
- Lista działających i zatrzymanych maszyn, odświeżana na żywo
- Nazwa hosta, system i jądro (Linux) lub kompilacja systemu (Windows)
- Konfiguracja i użycie procesora
- Użycie pamięci
- Adresy IP i nazwy kart sieciowych
- Partycje i zajętość dysków, z informacją „dysk pełny” przy 90%
- Przepustowość dysków i sieci
- Wykrywanie agenta gościa i jego wersja
- Różnica zegara, z przyciskiem synchronizacji
- Użytkownicy zalogowani w systemie gościa, z ostrzeżeniem przed zamknięciem, ponownym uruchomieniem, wymuszonym wyłączeniem i przywróceniem
- Podgląd surowego XML
- Przycisk ręcznego odświeżania

### Zasilanie
- Uruchamianie, zamykanie, ponowne uruchamianie, wymuszone wyłączanie, wstrzymywanie i wznawianie
- Restart systemu gościa (bez zatrzymywania maszyny)
- Zamykanie wszystkich maszyn

### Tworzenie i edycja maszyn
- Kreator ze wszystkimi opcjami maszyn wirtualnych TrueNAS
- Tworzenie maszyny z ISO lub z obrazu dysku
- Klonowanie, z nazwą dla każdego nowego dysku
- Usuwanie, opcjonalnie razem z dyskami
- Edycja ustawień i urządzeń: CD-ROM, dysk, karta sieciowa, konsola VNC lub SPICE
- Dodawanie do maszyny dysku z obrazu
- Przenoszenie zvol dysku do innego zbioru danych lub puli, razem z migawkami i zadaniami

### Obrazy
- Przesyłanie z komputera i pobieranie z adresu URL
- Formaty: `.iso`, `.img`, `.raw`, `.qcow2`, `.qed`, `.vmdk`, `.vhdx`, `.vdi`
- Automatyczne rozpakowywanie pobranych plików `.xz` i `.gz`
- Opcjonalne sprawdzanie SHA-256

### Migawki i zadania
- Lista migawek ZFS każdej maszyny
- Migawki z zamrożeniem systemu plików gościa
- Przywracanie i usuwanie
- Zaplanowane zadania migawek, z zamrożeniem gościa lub bez niego
- Przegląd zadań replikacji
- Edytor harmonogramu z kalendarzem i najbliższymi uruchomieniami

### Narzędzia gościa
- Resetowanie hasła w systemie gościa
- Dodawanie klucza SSH
- Trim dysków, na żądanie lub według harmonogramu

### Konsola
- Konsola VNC w przeglądarce (noVNC), bez dostępu do interfejsu WWW TrueNAS
- Ustawienie jakości dla obciążonych maszyn, automatyczne ponowne łączenie po zerwaniu
- Wklejanie tekstu do maszyny jako naciśnięć klawiszy, z 23 układami klawiatury

### Interfejs
- 13 języków: English, Español, Français, Deutsch, Português (Brasil), Italiano, Русский, Polski, हिन्दी, 简体中文, 日本語, 한국어, العربية
- Dostępność: obsługa klawiaturą, etykiety dla czytników ekranu, wysoki kontrast i ograniczenie ruchu
- 15 motywów kolorystycznych, jasnych i ciemnych
- Układ mobilny
- Token logowania

## Czego potrzebujesz

- Klucz API TrueNAS z rolą `FULL_ADMIN`
- Token logowania, który wybierasz samodzielnie

Bez nich Pademelon pokazuje tylko, co trzeba ustawić. Szczegóły: [documentation/access.md](../access.md).

## Pierwsze kroki

Pademelon wymaga agenta gościa QEMU w maszynach wirtualnych. Nie musisz zmieniać żadnych ustawień TrueNAS.

1. Zainstaluj agenta gościa w każdej maszynie.
2. Skopiuj [plik compose](../../docker-compose.yaml) i wdróż go na NAS. Podaj swój klucz API i token logowania. Wszystkie opcje: [docker-compose-examples.yaml](../../docker-compose-examples.yaml).
3. Otwórz `http://<your-nas>:8088`.

Przewodnik krok po kroku: [documentation/setup.md](../setup.md).

Pademelon jest przeznaczony do domowej sieci lokalnej. Nie udostępniaj go w internecie.

## Dokumentacja

Wszystkie strony (po angielsku): [documentation/README.md](../README.md).
