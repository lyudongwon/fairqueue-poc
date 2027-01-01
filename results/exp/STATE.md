# 상태

- 지금 단계: 1단계 측정 중 (2027-01-02 시작)
- 누적 실행: 0 / 300 (끝날 때마다 갱신. 이 브랜치에서 시작한 실행만 센다)
- 브랜치: `exp/adaptive` (`master` fe3f8aa에서 만듦)
- 시작할 때 남아 있던 `raw/gateway.jsonl`: 107개

## Docker 복구 기록
- 데이터 디스크를 `C:\Users\a8937\docker-backup-20270102`에 복사했고 해시가 원본과 같았다.
- `%LOCALAPPDATA%\Docker\run`을 `run.stale-20270102`로 바꾸고 켰다. 데이터는 그대로 남아 있었다.
- Gitea의 redis HEAD는 20bb2cf로 예전과 같다. 게이트웨이 테스트 통과.

## 다음 할 일
1. S0 r4가 0.34초 이하이고 무효가 아니면 `scripts/stage17.sh`, `scripts/stage16.sh` (합쳐서 18회)
2. 무효 검사, 검사 에이전트, `SUMMARY.md`
3. 2단계
