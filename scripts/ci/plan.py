"""develop 向け PR で、省略できる検証だけを選ぶ。"""
import os
import re
import subprocess


DOCUMENTS = {b"README.md", b"ARCHITECTURE.md", b"EEW.md"}
# Dockerfile.migration が取り込まない Bot 専用のパッケージだけを列挙。
# DB・共有パッケージ・新しいディレクトリは、依存を確認するまで full とする。
BOT_GO = re.compile(
    rb"(?:cmd/(?:server|racing|racing-(?:engine|p3|standard|v9)-sim)|"
    rb"domain/(?:racing|fgb)|interfaces|usecase)/[a-zA-Z0-9_-]+\.go"
)
RELEASE_PY = re.compile(rb"scripts/release/[a-zA-Z0-9_-]+\.py")


def classify(paths):
    if not paths or len(paths) > 3000:
        return "full", "empty or oversized diff"
    docs = bot = False
    for path in paths:
        if path in DOCUMENTS or (path.startswith(b"docs/") and path.endswith(b".md")):
            docs = True
        elif BOT_GO.fullmatch(path):
            bot = True
        elif not RELEASE_PY.fullmatch(path):
            return "full", "build, migration, shared or unclassified input"
    # Python は全区分で実行。文書変更時の Go 検証は #114 の方針を維持。
    if bot:
        return "bot", "Bot sources without migration inputs"
    if docs:
        return "docs", "allowlisted documents without image inputs"
    return "release", "only release Python sources"


def git(*args):
    return subprocess.check_output(["git", *args], timeout=30)


def plan(merge, base, head):
    try:
        # PR の head 単体ではなく、検証対象の merge preview とイベントの両親を照合。
        actual = git("rev-list", "--parents", "-1", "HEAD").decode("ascii").split()
        if actual != [merge, base, head]:
            return "full", "merge preview or parents unavailable/mismatched"
        # 改名を削除と追加に分ける。NUL 区切りなので改行入りのパスを分割しない。
        diff = git("diff", "--raw", "-z", "--no-renames", "--no-ext-diff", "HEAD^1", "HEAD", "--")
    except (OSError, subprocess.SubprocessError, UnicodeError):
        return "full", "git comparison unavailable"

    fields = diff.split(b"\0")
    if fields[-1] or len(fields) % 2 == 0:
        return "full", "incomplete diff"
    paths = []
    for header, path in zip(fields[::2], fields[1::2]):
        # 通常ファイル以外（symlink、submodule 等）をパス名だけで省略しない。
        if not re.fullmatch(rb":(?:000000|100644|100755) (?:000000|100644|100755) "
                            rb"[0-9a-f]+ [0-9a-f]+ [ADM]", header) or not path:
            return "full", "unrecognized file mode or status"
        paths.append(path)
    return classify(paths)


if __name__ == "__main__":
    selection, reason = plan(os.environ["GITHUB_SHA"], os.environ["BASE_SHA"], os.environ["HEAD_SHA"])
    with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as output:
        print(f"plan={selection}", file=output)
    with open(os.environ["GITHUB_STEP_SUMMARY"], "a", encoding="utf-8") as summary:
        print(f"CI plan: **{selection}** ({reason})", file=summary)
