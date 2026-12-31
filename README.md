# thefruit

thefruit는 코볼위키에서 사용하는 Go 위키 엔진입니다.
thetree의 공개 동작과 데이터 구조를 바탕으로 클린룸 방식으로 개발했습니다.
기존 엔진의 소스 코드를 사용하지 않았습니다.

## 라이선스

이 저장소의 새 엔진 코드는 [GNU AGPL v3.0](LICENSE) `AGPL-3.0-only`로 제공합니다.
수정한 서버를 네트워크로 제공할 때는 사용자가 해당 버전의 전체 대응 소스를 무료로 받을 수 있도록 눈에 띄는 링크를 제공하세요.
스킨 하단의 소스 링크가 실제 배포 버전을 가리키는지 확인하세요.

수정한 서버를 소스 공개 없이 운영하려면 [admin@square3a.ng](mailto:admin@square3a.ng)로 별도 라이선스를 문의하세요.
문의만으로 사용 허가가 부여되지는 않습니다. 별도 계약은 계약 당사자가 권리를 보유한 코드에만 적용됩니다.
스킨, 외부 라이브러리, 문서와 이미지 등 제3자 저작물에는 각 권리자의 라이선스가 적용됩니다.

## 로컬 실행

Git과 Go 1.26 이상이 필요합니다. 빈 작업 디렉터리에서 엔진과 [Riverty for thefruit](https://github.com/square3ang-lab/thefruit-skin-riverty)를 나란히 받으세요.
서버와 웹 테스트는 `../skin/templates/*.html`과 `../skin/assets/`를 사용합니다.

직접 의존성은 `go.mongodb.org/mongo-driver/v2` v2.11.0과 `golang.org/x/crypto` v0.62.0입니다.
간접 의존성 버전은 [go.mod](go.mod), 모듈 체크섬은 [go.sum](go.sum)에 있습니다.

```sh
git clone https://github.com/square3ang/the-fruit.git engine
git clone https://github.com/square3ang-lab/thefruit-skin-riverty.git skin
cd engine
go mod download
go mod verify
go test ./...
CGO_ENABLED=0 go build -trimpath -o koballwiki .
KOBALL_DEMO=1 ./koballwiki
```

<http://127.0.0.1:8080/>에서 예시 문서 세 개를 볼 수 있습니다.
데모는 MongoDB에 연결하지 않습니다. 종료하면 변경 사항이 사라집니다.
테스트도 독립된 메모리 저장소를 사용합니다. 데모에서는 익명 편집이 가능하므로 외부에 공개하지 마세요.
데모 관리자 로그인이 필요하면 `KOBALL_ADMIN_USER`와 bcrypt 해시 `KOBALL_ADMIN_HASH`를 환경에 설정하세요.

## 설정

| 환경 변수 | 기본값 | 용도 |
|---|---|---|
| `KOBALL_ADDR` | `127.0.0.1:8080` | 수신 주소 |
| `KOBALL_DEMO` | 꺼짐 | `1`이면 임시 메모리 저장소 |
| `KOBALL_MONGO_URI` | 없음 | 데모 외에는 필수. 비밀 설정으로 전달 |
| `KOBALL_DB` | `koballwiki` | MongoDB 데이터베이스 이름 |
| `KOBALL_READ_ONLY` | MongoDB `1`, 데모 `0` | `0`일 때만 변경 허용. 로그인·로그아웃은 읽기 전용에서도 허용 |
| `KOBALL_SKIN` | `../skin` | 실행 디렉터리 기준 경로 또는 절대 경로 |
| `KOBALL_SITE` | `코볼위키` | 사이트 이름 |
| `KOBALL_HOME` | `코볼위키:대문` | `/`에서 이동할 문서 |
| `KOBALL_ORIGIN` | `http://127.0.0.1:8080` | OpenSearch에 노출할 외부 주소, 끝에 `/` 생략 |
| `KOBALL_FILE_BASE` | 없음 | 기존 이미지의 공개 주소. 예: `https://koballimg.square3a.ng` |

## HTTP

문서 이름은 UTF-8 경로로 인코딩합니다. `?rev=N`에서 `N`은 양의 정수입니다.

- `GET /w/{title}`, `/raw/{title}`, `/api/document/{title}`: 최신 판 또는 `?rev=N`. `?noredirect=1`로 넘겨주기를 중지합니다.
- `GET /history/{title}`: 최근 100판. `/RecentChanges`, `/search?q=검색어`, `/search/{query}`는 최대 50건입니다.
- `GET /go?q=검색어`, `/random`, `/opensearch.xml`: 문서 이동, 임의 문서, 브라우저 검색 설정.
- `GET /api/search?q=검색어`, `/api/recent`: 공개 메타데이터 JSON 배열. `/api/suggest?q=검색어`는 `[검색어, 제목 배열]`을 반환합니다.
- `GET /edit/{title}` 또는 `/revert/{title}?rev=N`에서 양식과 쿠키를 받습니다. 동일 출처에서 `application/x-www-form-urlencoded`로 제출합니다.
- `POST /edit/{title}`: `csrf`, `base`(기준 판, 새 문서 `0`), `text`(최대 2 MiB), `summary`(500자 이내).
- `POST /revert/{title}`: `csrf`, `base`, `rev`(복원할 판), `summary`. 서버가 과거 원문을 읽어 새 판을 만듭니다.
- 저장 성공은 `303`, 편집 충돌은 `409`입니다. 충돌 화면에서 변경 내용을 복사한 뒤 최신 판과 비교하세요.
- `/member/login`, `/member/logout`, `/admin`, `/discuss/{title}`, `/thread/{id}`, `/RecentDiscuss`: 계정, 관리, 토론.
- `GET /healthz`: 프로세스와 MongoDB 연결 확인. 실제 권한과 문서 호환성은 별도로 검증합니다.

운영 환경에서는 관리자도 기존 이메일과 비밀번호로 로그인합니다.
기존 사이트의 `use_email_verification=false` 설정을 기준으로 하며 새 TOTP 등록은 요구하지 않습니다.
다른 사이트로 이전할 때는 기존 추가 인증 설정과 계정 제한을 먼저 확인하세요.

## 전환 전 확인

1. TLS 프록시에서 원래 `Host`를 유지하세요. MongoDB 모드의 쿠키는 HTTPS가 필요합니다. 세션과 요청 횟수는 단일 프로세스 메모리에 있습니다.
2. 격리된 복제본에서 대문, 틀, 이미지, 검색, 역사, 원문, 기존 계정과 접근 제한을 확인하세요. 운영 DB를 테스트 대상으로 쓰지 마세요.
3. 복제본에서만 쓰기를 켜고 편집, 충돌, 되돌리기, 토론, 관리 기록을 검증하세요. MongoDB 모드에서는 기존 익명 사용자 차단을 안전하게 적용할 수 없어 쓰기에 로그인이 필요합니다.
4. 이전 서버의 쓰기를 중지하고 최종 백업을 확보한 후 전환하세요. 새 판은 `koball_revisions`에 추가합니다. 기존 서버는 새 컬렉션을 읽지 못합니다. 새 쓰기가 발생했다면 롤백 전에 변경분을 보존하고 재적용 절차를 확인하세요.

기존 이미지 읽기만 지원합니다. 파일 업로드, 계정 가입·복구, 문서 이동·삭제, 전체 기존 API 호환은 제공하지 않습니다.
나무마크에서 임의 HTML과 안전성을 확인하지 못한 스타일은 실행하지 않습니다.
