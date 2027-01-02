# 상태

- 지금 단계: 4단계 끝(1회차에서 멈춤, 전환 안 씀). 공정 큐잉만 뺀 S90 측정 중
- 누적 실행: 227 / 300 (stage25가 6회 더함)
- 브랜치: `exp/adaptive` (`master` fe3f8aa에서 만듦)
- 시작할 때 남아 있던 `raw/gateway.jsonl`: 107개

## Docker 복구 기록
- 데이터 디스크를 `C:\Users\a8937\docker-backup-20270102`에 복사했고 해시가 원본과 같았다.
- `%LOCALAPPDATA%\Docker\run`을 `run.stale-20270102`로 바꾸고 켰다. 데이터는 그대로 남아 있었다.
- Gitea의 redis HEAD는 20bb2cf로 예전과 같다. 게이트웨이 테스트 통과.

## 다음 할 일
1. `sh scripts/stage25.sh` (끝난 실행은 건너뛴다). S66과 비교
2. stage24의 2, 3회차는 재지 않는다 (사용자 지시)
3. 검사 에이전트, 요약, 5단계(Anubis)
