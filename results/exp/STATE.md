# 상태

- 지금 단계: 3단계. `scripts/stage19.sh` 측정 중
- 누적 실행: 34 / 300 (이 브랜치에서 시작한 실행만 센다. 짧은 시운전은 `results/invalid/smoke`에 두고 세지 않는다)
- 브랜치: `exp/adaptive` (`master` fe3f8aa에서 만듦)
- 시작할 때 남아 있던 `raw/gateway.jsonl`: 107개

## Docker 복구 기록
- 데이터 디스크를 `C:\Users\a8937\docker-backup-20270102`에 복사했고 해시가 원본과 같았다.
- `%LOCALAPPDATA%\Docker\run`을 `run.stale-20270102`로 바꾸고 켰다. 데이터는 그대로 남아 있었다.
- Gitea의 redis HEAD는 20bb2cf로 예전과 같다. 게이트웨이 테스트 통과.

## 다음 할 일
1. `sh scripts/stage19.sh` (75회, 끝난 실행은 건너뛴다). 기준은 S52
2. 효과가 있던 것을 합치고 하나씩 빼 본다. 공격 없을 때도 잰다
3. 검사 에이전트, 요약, 4단계
