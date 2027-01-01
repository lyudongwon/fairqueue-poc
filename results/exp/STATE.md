# 상태

- 지금 단계: 시작 전 점검에서 **멈춤** (2027-01-02). 실험은 아직 한 번도 안 돌렸다.
- 누적 실행: 0 / 300
- 브랜치: `exp/adaptive` (`master` fe3f8aa에서 만듦)
- 남아 있는 `raw/gateway.jsonl`: 107개

## 멈춘 이유
Docker Desktop이 시작하지 못한다. 지난번에 남은 소켓 파일 `%LOCALAPPDATA%\Docker\run\dockerInference`를 지우지 못해서다.
고치려면 이 폴더 밖을 바꿔야 한다(지시서 7장).

오류 창에서 2027-01-02 02:48에 "Reset to factory defaults"가 눌렸다. 데이터 디스크 `docker_data.vhdx`(71GB)는 파일로 남아 있다.
디스크 안의 내용과, 다음에 켤 때 초기화가 이어지는지는 확인하지 못했다.

## 선택지
1. 데이터 디스크를 먼저 복사하고 `run` 폴더 이름을 바꾼 뒤 Docker를 켠다. 디스크 71GB를 더 쓴다(남은 공간 약 239GB).
2. 복사 없이 `run` 폴더 이름만 바꾸고 켠다. 초기화가 이어지면 Docker 데이터가 없어질 수 있다.

Gitea 데이터가 없어졌으면 `make stage1`의 시드 단계로 다시 만든다. 이 경우 redis 저장소가 그동안 바뀌었으니 예전 결과와 바로 비교하지 않는다.

## 끝난 것
- 무효 검사 스크립트 `scripts/check_run.py`. 기존 실행 10개로 시험했고 S22, S26의 rotating을 무효로 잡아낸다.

## 다음 할 일
1. Docker를 켜고 Gitea 데이터를 확인한다.
2. S0를 1회 돌린다. 사람 p95가 0.34초를 넘으면 PC 부하부터 찾는다.
3. 1단계: S31, S32를 3회씩, 이어서 `scripts/stage16.sh`.
