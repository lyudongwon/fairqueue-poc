# 상태

- 지금 단계: 4단계 본 비교(stage24) 측정 중
- 누적 실행: 212 / 300 (stage24가 45회 더함)
- 브랜치: `exp/adaptive` (`master` fe3f8aa에서 만듦)
- 시작할 때 남아 있던 `raw/gateway.jsonl`: 107개

## Docker 복구 기록
- 데이터 디스크를 `C:\Users\a8937\docker-backup-20270102`에 복사했고 해시가 원본과 같았다.
- `%LOCALAPPDATA%\Docker\run`을 `run.stale-20270102`로 바꾸고 켰다. 데이터는 그대로 남아 있었다.
- Gitea의 redis HEAD는 20bb2cf로 예전과 같다. 게이트웨이 테스트 통과.

## 다음 할 일
1. `sh scripts/stage24.sh` (끝난 실행은 건너뛴다)
2. `python analysis/exp_table.py S80_walk ...`, `python analysis/control.py S80 S81 S82`로 판정
3. 검사 에이전트, 요약, 5단계(Anubis)
