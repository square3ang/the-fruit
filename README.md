# thefruit

thefruit는 Go와 MongoDB로 만든 위키 엔진입니다.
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

의존성 버전은 [go.mod](go.mod), 모듈 체크섬은 [go.sum](go.sum)에 있습니다.

```sh
git clone https://github.com/square3ang/the-fruit.git engine
git clone https://github.com/square3ang-lab/thefruit-skin-riverty.git skin
cd engine
go mod download
go mod verify
go test ./...
CGO_ENABLED=0 go build -trimpath -o thefruit .
KOBALL_DEMO=1 ./thefruit
```

<http://127.0.0.1:8080/>에서 예시 문서 세 개를 볼 수 있습니다.
데모는 MongoDB에 연결하지 않습니다. 종료하면 변경 사항이 사라집니다.
테스트도 독립된 메모리 저장소를 사용합니다. 데모에서는 익명 편집이 가능하므로 외부에 공개하지 마세요.
데모 관리자 로그인이 필요하면 `KOBALL_ADMIN_USER`와 bcrypt 해시 `KOBALL_ADMIN_HASH`를 환경에 설정하세요.

공개 배포 시 두 저장소의 변경 사항을 먼저 공개하고, 수정 사항이 없는 체크아웃에서 다음과 같이 빌드하세요.
두 커밋 ID를 모두 생략하면 하단 링크는 저장소 첫 화면을 가리킵니다.

```sh
CGO_ENABLED=0 go build -trimpath -o thefruit \
  -ldflags "-X main.engineRevision=$(git rev-parse HEAD) -X main.skinRevision=$(git -C ../skin rev-parse HEAD)" .
```

## 설정

| 환경 변수 | 기본값 | 용도 |
|---|---|---|
| `KOBALL_ADDR` | `127.0.0.1:8080` | 수신 주소 |
| `KOBALL_DEMO` | 꺼짐 | `1`이면 임시 메모리 저장소 |
| `KOBALL_MONGO_URI` | 없음 | 데모 외에는 필수. 비밀 설정으로 전달 |
| `KOBALL_DB` | 이전 버전과 동일 | MongoDB 데이터베이스 이름. 새 설치에서는 `thefruit` 등 명시 권장 |
| `KOBALL_READ_ONLY` | MongoDB `1`, 데모 `0` | `0`일 때만 변경 허용. 로그인·로그아웃은 읽기 전용에서도 허용 |
| `KOBALL_SKIN` | `../skin` | 실행 디렉터리 기준 경로 또는 절대 경로 |
| `KOBALL_SITE` | `thefruit` | 사이트 이름 |
| `KOBALL_HOME` | `대문` | `/`에서 이동할 문서 |
| `KOBALL_PROJECT` | 대문이 `사이트명:문서명`이면 사이트명, 그 외에는 이전 버전과 동일 | 프로젝트 이름공간. 기존 데이터의 이름공간과 일치해야 합니다. 예: `예시위키` |
| `KOBALL_ARCHIVE_STATUS_ZERO` | 꺼짐 | 삭제하지 않은 옛 토론 중 기본적으로 상태 2만 읽기 전용으로 표시합니다. 상태 0도 공개했던 위키만 `1`로 설정하세요. 문서 읽기 권한은 그대로 적용됩니다. |
| `KOBALL_LOGO` | 없음 | 기본 로고 이미지 주소 |
| `KOBALL_LOGO_DARK` | 없음 | 어두운 테마용 이미지 주소. 생략하면 기본 로고 사용 |
| `KOBALL_GRANT_ADMIN_IDS` | 없음 | 관리자 권한을 부여·회수할 기존 관리자의 UUID 목록. 공백 없이 쉼표로 구분 |
| `KOBALL_SIGNUP` | 꺼짐 | `1`이면 쓰기 가능한 MongoDB 환경에서 `/member/signup` 활성화 |
| `KOBALL_ORIGIN` | `http://127.0.0.1:8080` | OpenSearch에 노출할 외부 주소, 끝에 `/` 생략 |
| `KOBALL_FILE_BASE` | 없음 | 이미지의 공개 주소. 예: `https://images.example.org` |

기존 배포에서는 업그레이드 전에 `KOBALL_SITE`, `KOBALL_HOME`, `KOBALL_DB`를 명시하세요.
이전 `logo_url`은 `KOBALL_LOGO`로 옮기세요. `/admin`에서 저장하면 `koball_audit`의 최신 설정이 환경 변수보다 우선합니다.
로고는 HTTPS 주소 또는 `/`로 시작하는 경로를 사용하세요. 두 칸을 비워 저장하면 사이트 이름이 표시됩니다.
외부 이미지는 방문자 브라우저가 직접 불러옵니다. 신뢰하는 공개 주소만 사용하세요.

업로드할 때 `S3_PUBLIC_HOST`에 버킷의 공개 HTTPS 주소를 지정하고 다음 방식 중 하나를 선택하세요.

- S3 호환 API: `S3_ENDPOINT`(HTTPS), `S3_REGION`(R2는 `auto`), `S3_FORCE_PATH_STYLE=true`, `S3_BUCKET_NAME`, `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY`.
- R2 업로드 전용 Worker: `R2_UPLOAD_URL`(경로 없이 `https://<worker>`), `R2_UPLOAD_TOKEN`(무작위 32바이트를 소문자 16진수 64자로 표기). Worker는 삭제를 지원하지 않으므로 DB 저장 실패 시 로그에 남은 객체 키를 확인하세요.

접근 키와 토큰은 서버의 비밀 설정으로 전달하세요. `KOBALL_FILE_BASE`가 있으면 공개 주소보다 우선합니다.
PNG·JPEG·WebP는 파일당 10 MiB, 1,600만 픽셀까지 지원합니다. 원본 EXIF 정보도 공개됩니다.
저장 결과가 불분명할 때는 서버 로그의 객체 키와 문서 이력을 대조한 뒤 미사용 파일을 정리하세요.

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
- `/member/mypage`, `/member/starred_documents`: 내 정보와 관심 문서. 비밀번호 변경 시 현재 비밀번호를 확인하고 모든 세션을 종료합니다.
- `/acl/{title}`, `/BlockHistory`: 현재 사용자의 문서 권한과 차단 내역.
- `/new_edit_request/{title}`, `/edit_requests?mine=1`, `/edit_request/{id}`: 편집 요청 작성·조회·철회. 요청자 외의 편집자가 최신 판을 기준으로 요청을 승인하거나 거절합니다.
- `/Upload`, `/upload`: 이미지 업로드와 교체. S3 호환 저장소 설정이 필요합니다.
- `GET /healthz`: 프로세스와 MongoDB 연결 확인. 실제 권한과 문서 호환성은 별도로 검증합니다.

운영 환경에서는 관리자도 기존 이메일과 비밀번호로 로그인합니다.
기존 사이트의 `use_email_verification=false` 설정을 기준으로 하며 새 TOTP 등록은 요구하지 않습니다.
다른 사이트로 이전할 때는 기존 추가 인증 설정과 계정 제한을 먼저 확인하세요.

`/admin`은 차단되지 않은 `admin`과 `developer`가 사용합니다. `/developer`는 `developer` 전용입니다.
`developer`는 저장된 권한을 바꾸지 않고 관리자 기능과 이름공간 ACL, 그룹 관리, 판 숨김, 일괄 복원을 사용합니다.
일반 관리자는 각각 `nsacl`, `aclgroup`, `hide_revision`, `batch_revert`가 필요합니다.
관리자 부여·회수에는 명시적 `admin`이 필수입니다. 추가로 `grant`가 있거나 `KOBALL_GRANT_ADMIN_IDS`에 등록되어야 합니다.
`developer` 계정은 관리자 부여·회수 대상에서 제외합니다.
운영자가 계정의 UUID를 확인한 뒤 서버 환경에 등록하고 재시작하세요. 등록만으로 계정 권한이 바뀌지 않습니다.
사용자 이름으로 검색한 뒤 변경 사유와 본인 비밀번호를 입력하세요. 자신의 권한은 변경할 수 없습니다.
비밀번호와 권한 변경은 `users`의 해당 필드와 `koballAccountAudit`에 함께 기록하며 관리 내역에도 남습니다.
백업·복구 시 계정과 `koball_` 컬렉션을 함께 보존하세요.

회원 가입은 이메일 인증 없이 일반 계정을 만듭니다. 기존 가입 정책과 `users` 컬렉션의 제약 조건을 확인한 뒤 켜세요.
로그인이 성공하면 계정과 시각을 `koball_logins`에 기록합니다. 읽기 전용에서는 기록하지 않습니다.
내 정보에서는 본인의 최근 로그인 20건, 관리 화면에서는 전체 계정의 최근 로그인 20건을 볼 수 있습니다.
새 토론의 주제 변경, 댓글 숨김·복원, 토론 삭제·복원은 원문을 유지하고 관리 기록을 적용합니다. 이전 엔진의 토론은 읽기 전용입니다.

### 문서 접근 권한

`/acl/{title}`에서 관리자는 문서별 규칙을, 권한이 있는 운영자는 이름공간 전체 규칙과 전역 ACL 그룹을 관리합니다.
`/aclgroup`에서 일반 관리자는 그룹 이름을 조회합니다. `aclgroup`이 있는 관리자와 개발자는 구성원을 추가·제외하고 공개 기록을 숨길 수 있습니다.
문서·이름공간별로 토론 생성과 댓글을 따로 제한합니다. ACL 변경을 제한하는 규칙은 이름공간 관리 권한이 필요합니다. 개발자는 복구를 위해 ACL 변경 제한에서 제외합니다.
가입 후 15일, 문서·위키 기여 여부, 사용자·그룹과 조건 반전을 지원합니다. 기여 여부는 숨겨진 판을 제외한 기여 내역을 기준으로 합니다.
조회에 실패한 조건은 반전해도 접근을 거부합니다. 외부 프록시 사용 환경에서 IP·지역·인증 상태를 추정하지 않습니다.
읽기를 제한한 경우에도 관리자는 같은 주소에서 규칙을 해제할 수 있습니다. 문서 본문에는 읽기 제한이 그대로 적용됩니다.
작업별로 이름공간과 문서 규칙을 모두 적용합니다. 거부가 우선하며 허용 규칙이 있으면 하나 이상 일치해야 합니다.
예를 들어 특정 그룹에만 읽기를 허용하려면 해당 그룹의 읽기 허용 규칙을 추가하세요. 모두 거부를 함께 등록하면 그룹도 읽을 수 없습니다.
사용자와 그룹 구성원은 계정 UUID로 식별합니다. 같은 범위·작업·대상에 내린 마지막 결정만 적용하며 만료·해제 시 이전 결정은 되살아나지 않습니다.
추가 규칙과 변경 사유는 `koball_audit`에 함께 기록합니다. 이전 엔진은 이 제한을 읽지 못합니다.

추가 규칙은 기존 이름공간 권한을 넓히지 않습니다. 지원하지 않는 기존 문서별 ACL이나 그룹 항목이 있으면 접근을 거부합니다.
읽기는 모든 작업의 전제입니다. 복원·이동·삭제에는 편집 권한도 필요하며 이동·삭제는 관리자만 할 수 있습니다.
이동은 본문을 새 문서에 복사합니다. 원본이나 대상에 추가 읽기 규칙이 있거나 기존 권한으로 공개되지 않은 경우 이동할 수 없습니다.
로그인한 사용자는 보호 문서에도 토론 ACL과 편집 요청 ACL이 허용하면 편집을 요청할 수 있습니다. 차단된 사용자는 요청할 수 없습니다.
이미 공개한 외부 파일 URL은 위키 ACL만으로 회수할 수 없습니다. 비공개 파일은 저장소 접근 정책을 별도로 확인하세요.

## 전환 전 확인

1. TLS 프록시에서 원래 `Host`를 유지하세요. MongoDB 모드의 쿠키는 HTTPS가 필요합니다. 세션과 요청 횟수는 단일 프로세스 메모리에 있습니다.
2. 격리된 복제본에서 대문, 틀, 이미지, 검색, 역사, 원문, 기존 계정과 접근 제한을 확인하세요. 운영 DB를 테스트 대상으로 쓰지 마세요.
3. 복제본에서만 쓰기를 켜고 편집, 충돌, 되돌리기, 토론, 관리 기록을 검증하세요. MongoDB 모드에서는 기존 익명 사용자 차단을 안전하게 적용할 수 없어 쓰기에 로그인이 필요합니다.
4. 이전 서버의 쓰기를 중지하고 최종 백업을 확보한 후 전환하세요. 새 판은 `koball_revisions`에 추가합니다. 기존 서버는 새 컬렉션을 읽지 못합니다. 새 쓰기가 발생했다면 롤백 전에 변경분을 보존하고 재적용 절차를 확인하세요.

계정 복구와 전체 기존 API 호환은 제공하지 않습니다.
나무마크에서 임의 HTML과 안전성을 확인하지 못한 스타일은 실행하지 않습니다.
