# server-storage
파일시스템에 저장하고 public하게 접근할 수 있도록 하는 서버

- http://localhost:80 : 파일 목록 조회
- http://localhost:80/dashboard.html : 파일 업로드
- http://localhost:80/file.html?file=filename : 파일 상세 보기
- http://localhost:80/md.html : 마크다운 에디터 (새 파일)
- http://localhost:80/md.html?file=name.md : 마크다운 편집
- http://localhost:80/md.html?file=name.md&view=1 : 마크다운 렌더링 보기 (읽기 전용)

# 핵심 기능
- 파일 업로드
- 파일 삭제
- 파일 목록 조회
- 파일 다운로드
- 마크다운 편집/미리보기/저장 (`GET /md/:name`, `PUT /md/:name`, `.md`/`.markdown` 만 허용)

# 사용 테크
- frontend : 순수 html, css, js (+ CDN: marked, DOMPurify, highlight.js)
- backend : nodejs, express