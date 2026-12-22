"""Exercise the Go installer against an HTTP server with real curl and tar."""

import io
import os
import subprocess
import tarfile
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from tempfile import TemporaryDirectory
from threading import Thread


INSTALLER = Path(__file__).resolve().parent / "docker/install-go.sh"


class GoInstallerTest(unittest.TestCase):
    def run_installer(self, responses):
        requests = []

        class ArchiveServer(BaseHTTPRequestHandler):
            def do_GET(self):
                requested_range = self.headers.get("Range")
                requests.append(requested_range)
                code, headers, body = responses(requested_range, len(requests))
                self.send_response(code)
                for name, value in headers.items():
                    self.send_header(name, str(value))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *_):
                pass

        with TemporaryDirectory() as directory, HTTPServer(("127.0.0.1", 0), ArchiveServer) as server:
            worker = Thread(target=server.serve_forever, kwargs={"poll_interval": 0.05})
            worker.start()
            try:
                # Replace the download origin and keep extraction and apt changes out of the host.
                result = subprocess.run(
                    ["bash", "-c", """
apt-get() { :; }
rm() { [[ $1 == -rf && $2 == /var/lib/apt/lists/* ]] || command rm "$@"; }
curl() { command curl --noproxy '*' "${@:1:$#-1}" "$ARCHIVE_URL"; }
tar() {
    if [[ $1 == -C && $2 == /usr/local ]]; then
        shift 2
        command tar -C "$PWD" "$@"
        return
    fi
    command tar "$@"
}
export -f apt-get rm curl tar
bash "$1" 1.27.5
""", "_", str(INSTALLER)],
                    cwd=directory,
                    env={**os.environ, "ARCHIVE_URL": f"http://127.0.0.1:{server.server_port}", "TMPDIR": directory},
                    capture_output=True,
                    text=True,
                    timeout=20,
                )
            finally:
                server.shutdown()
                worker.join()
            installed = Path(directory, "go/bin/go")
            return result, requests, installed.read_bytes() if installed.exists() else None

    def archive(self, path="go/bin/go"):
        archive = io.BytesIO()
        with tarfile.open(fileobj=archive, mode="w:gz") as contents:
            binary = tarfile.TarInfo(path)
            binary.size = len(b"go fixture")
            contents.addfile(binary, io.BytesIO(b"go fixture"))
        return archive.getvalue()

    def test_resumes_an_interrupted_transfer(self):
        archive = self.archive()
        offset = len(archive) // 2

        def respond(requested_range, attempt):
            if attempt == 1:
                return 200, {"Content-Length": len(archive)}, archive[:offset]
            if requested_range != f"bytes={offset}-":
                return 400, {}, b"Expected a resumed request"
            return 206, {
                "Content-Length": len(archive) - offset,
                "Content-Range": f"bytes {offset}-{len(archive) - 1}/{len(archive)}",
            }, archive[offset:]

        result, requests, installed = self.run_installer(respond)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(requests, [None, f"bytes={offset}-"])
        self.assertEqual(installed, b"go fixture")

    def test_restarts_when_the_server_rejects_the_range_on_the_final_retry(self):
        archive = self.archive()
        offset = len(archive) // 2
        for status in (200, 416):
            with self.subTest(status=status):
                def respond(requested_range, attempt):
                    if attempt <= 3:
                        return 503, {}, b""
                    if attempt == 4:
                        return 200, {"Content-Length": len(archive)}, archive[:offset]
                    if requested_range and status == 416:
                        return 416, {"Content-Range": f"bytes */{len(archive)}"}, b""
                    return 200, {"Content-Length": len(archive)}, archive

                result, requests, installed = self.run_installer(respond)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(requests, [None] * 4 + [f"bytes={offset}-", None])
                self.assertEqual(installed, b"go fixture")

    def test_recovers_on_the_fourth_retry(self):
        archive = self.archive()

        def respond(_requested_range, attempt):
            if attempt <= 4:
                return 503, {}, b""
            return 200, {}, archive

        result, requests, installed = self.run_installer(respond)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(len(requests), 5)
        self.assertEqual(installed, b"go fixture")

    def test_does_not_install_unavailable_or_invalid_archives(self):
        for code, body, message in (
            (503, b"", "Cannot download Go"),
            (200, b"not a tarball", "Invalid Go"),
            (200, self.archive("other/bin/go"), "Invalid Go"),
        ):
            with self.subTest(code=code):
                result, requests, installed = self.run_installer(lambda *_: (code, {}, body))
                self.assertNotEqual(result.returncode, 0)
                self.assertIn(message, result.stderr)
                self.assertEqual(len(requests), 5 if code == 503 else 1)
                self.assertIsNone(installed)


if __name__ == "__main__":
    unittest.main()
