<p align="center">
  <a href="../../README.md">English</a> ·
  <a href="README.zh-Hans.md">简体中文</a> ·
  <a href="README.ja.md">日本語</a> ·
  <b>한국어</b> ·
  <a href="README.hi.md">हिन्दी</a> ·
  <a href="README.fr.md">Français</a> ·
  <a href="README.de.md">Deutsch</a> ·
  <a href="README.es.md">Español</a> ·
  <a href="README.it.md">Italiano</a> ·
  <a href="README.ru.md">Русский</a> ·
  <a href="README.pt-BR.md">Português (Brasil)</a> ·
  <a href="README.pl.md">Polski</a> ·
  <a href="README.ar.md">العربية</a>
</p>

# Pademelon

> 이 페이지는 기계 번역 초안이며 아직 원어민의 검토를 받지 않았습니다. 내용이 다르면 [영어판](../../README.md)을 기준으로 합니다. [번역 개선](../../CONTRIBUTING.md)을 환영합니다.

[웹사이트](https://perkyquirky.github.io/Pademelon/) · [샘플 데이터 데모](https://perkyquirky.github.io/Pademelon/demo/)

## Pademelon이란?

Pademelon은 TrueNAS Scale의 libvirt/KVM 가상 머신을 더 편하게 쓰기 위해 개발하고 있습니다. 현재 TrueNAS의 기능은 아쉬운 점이 많습니다.

저는 VM을 5대 이하로만 실행하면 되기 때문에, TrueNAS를 Proxmox 같은 곳에 가상화하기보다 이미 있는 기능을 그대로 쓰는 단순함이 좋습니다. 그렇다고 TrueNAS의 가상화 경험이 나빠야 할 이유는 없습니다. QEMU 게스트 에이전트를 활용할 수 있으니 더욱 그렇습니다.

![Pademelon](../../images/Screenshot.png)

## 파데멜론은 어떤 동물인가요?

파데멜론은 캥거루나 왈라비와 비슷한 호주 토종 유대류입니다. 대체로 몸집이 작아 쿼카와 비슷합니다. 다만 파데멜론은 캥거루과 동물의 한 무리를 가리키고, 쿼카는 자기 속의 유일한 종입니다.

## 왜 Pademelon이라는 이름인가요?

유대류는 새끼를 주머니에 넣고 다닙니다. 그 모습이 안에서 VM이 돌아가는 하이퍼바이저를 떠올리게 합니다.

그리고 정말 귀엽습니다.

## 기능

TrueNAS Scale 25.10에서 Windows Server 2022와 Ubuntu Server 24.04 게스트로 테스트했습니다.

### 모니터링
- 실행 중이거나 중지된 VM 목록, 실시간 새로 고침
- 호스트 이름, OS, 커널(Linux) 또는 OS 빌드(Windows)
- CPU 구성과 사용률
- 메모리 사용량
- IP 주소와 NIC 이름
- 드라이브 파티션과 사용량, 90%에서 "디스크 가득 참" 표시
- 디스크와 네트워크 처리량
- 게스트 에이전트 감지와 에이전트 버전
- 시계 오차와 시계 동기화 버튼
- 로그인한 게스트 사용자, 종료·재부팅·강제 끄기·복원 전에 경고
- 원본 XML 뷰어
- 수동 새로 고침 버튼

### 전원
- 시작, 종료, 재부팅, 강제 끄기, 일시 중지, 재개
- 게스트 OS 다시 시작(VM은 그대로 유지)
- 모든 VM 종료

### VM 생성과 편집
- TrueNAS의 모든 VM 옵션을 갖춘 생성 마법사
- ISO 또는 디스크 이미지로 VM 생성
- 복제, 새 디스크마다 이름 지정
- 삭제, 디스크도 함께 삭제 가능
- 설정과 장치 편집: CD-ROM, 디스크, NIC, VNC 또는 SPICE 콘솔
- 디스크 이미지로 VM에 디스크 추가
- 디스크의 zvol을 스냅샷, 작업과 함께 다른 데이터세트나 풀로 이동

### 이미지
- 컴퓨터에서 업로드하거나 URL에서 다운로드
- 형식: `.iso`, `.img`, `.raw`, `.qcow2`, `.qed`, `.vmdk`, `.vhdx`, `.vdi`
- 다운로드한 `.xz`와 `.gz` 자동 압축 해제
- SHA-256 확인(선택 사항)

### 스냅샷과 작업
- VM별 ZFS 스냅샷 목록
- 게스트 파일 시스템을 동결하고 스냅샷 생성
- 복원과 삭제
- 예약 스냅샷 작업, 게스트 동결 여부 선택 가능
- 복제 작업 개요
- 달력과 다음 실행 시간을 보여 주는 일정 편집기

### 게스트 도구
- 게스트 비밀번호 재설정
- SSH 키 추가
- 디스크 trim, 직접 실행하거나 일정에 따라 실행

### 콘솔
- 브라우저에서 쓰는 VNC 콘솔(noVNC), TrueNAS 웹 화면에 접속할 필요 없음
- 부하가 큰 VM을 위한 화질 설정, 연결이 끊기면 자동 재연결
- 텍스트를 키 입력으로 VM에 붙여넣기, 키보드 배열 23가지 지원

### 인터페이스
- 13개 언어: English, Español, Français, Deutsch, Português (Brasil), Italiano, Русский, Polski, हिन्दी, 简体中文, 日本語, 한국어, العربية
- 접근성: 키보드 사용, 스크린 리더 레이블, 고대비, 동작 줄이기 지원
- 밝은 테마와 어두운 테마를 포함한 15가지 색상 테마
- 모바일 레이아웃
- 로그인 토큰

## 필요한 것

- `FULL_ADMIN` 권한이 있는 TrueNAS API 키
- 직접 정한 로그인 토큰

이 둘이 없으면 Pademelon은 무엇을 설정해야 하는지만 알려 줍니다. 자세한 내용: [documentation/access.md](../access.md)

## 시작하기

Pademelon을 쓰려면 VM에 QEMU 게스트 에이전트가 있어야 합니다. TrueNAS 설정은 바꿀 필요가 없습니다.

1. 각 VM에 게스트 에이전트를 설치합니다.
2. [compose 파일](../../docker-compose.yaml)을 복사하고 API 키와 로그인 토큰을 넣어 NAS에 배포합니다. 모든 옵션: [docker-compose-examples.yaml](../../docker-compose-examples.yaml)
3. `http://<your-nas>:8088`을 엽니다.

단계별 안내: [documentation/setup.md](../setup.md)

Pademelon은 가정용 LAN을 위한 것입니다. 인터넷에 노출하지 마세요.

## 문서

모든 페이지(영어): [documentation/README.md](../README.md)
