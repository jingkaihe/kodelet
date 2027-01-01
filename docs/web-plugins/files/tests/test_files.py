"""Exercise Files without a Kodelet installation, network or user configuration."""

import io
import json
import os
import socket
import subprocess
import sys
import tempfile
import unittest
from importlib.machinery import SourceFileLoader
from importlib.util import module_from_spec, spec_from_loader
from pathlib import Path
from unittest.mock import patch

SCRIPT = Path(__file__).resolve().parents[1] / "extensions/files/kodelet-extension-files"
loader = SourceFileLoader("files", str(SCRIPT))
files = module_from_spec(spec_from_loader("files", loader))
loader.exec_module(files)


def frame(message):
    data = json.dumps({"jsonrpc": "2.0", **message}).encode()
    return b"Content-Length: %d\r\n\r\n" % len(data) + data


def initialize(version=1, host="runner"):
    capabilities = {} if not version else {"workspaceRpc": {"version": version}}
    return frame(
        {
            "id": 1,
            "method": "extension.initialize",
            "params": {"capabilities": capabilities, "extension": {"host": host}},
        }
    )


class Files(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(dir="/tmp")
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name) / "workspace"
        self.root.mkdir()

    def call(self, method, path, **extra):
        return {
            "name": "files." + method,
            "version": 1,
            "input": {"path": path, **extra},
            "context": {"cwd": str(self.root), "plugin": "files", "runnerId": "runner"},
        }

    def request(self, *calls, init=None):
        stream = init or initialize()
        for index, call in enumerate(calls, start=2):
            stream += frame({"id": index, "method": "extension.rpc.execute", "params": call})
        reply = subprocess.run(
            [SCRIPT],
            input=stream,
            capture_output=True,
            cwd=self.root,
            check=True,
            timeout=8,
        )
        self.assertEqual(reply.stderr, b"")
        messages = list(files.frames(io.BytesIO(reply.stdout)))
        self.assertEqual([m["id"] for m in messages], list(range(1, len(calls) + 2)))
        return messages

    def test_only_dedicated_host_registers_rpc(self):
        for init in (initialize(0), initialize(2), initialize(host="daemon")):
            registration, denied = self.request(self.call("list", "."), init=init)
            self.assertNotIn("rpcMethods", registration["result"])
            self.assertEqual(denied["error"]["code"], -32601)
        registration = self.request()[0]["result"]
        self.assertNotIn("tools", registration)
        self.assertEqual(
            [m["name"] for m in registration["rpcMethods"]], ["files.list", "files.read"]
        )
        for method in registration["rpcMethods"]:
            self.assertEqual(method["version"], 1)
            self.assertEqual(method["inputSchema"]["required"], ["path"])
            self.assertEqual(method["outputSchema"]["type"], "object")

    def test_pages_in_folder_first_order_and_hidden_toggle(self):
        (self.root / "Z").mkdir()
        (self.root / ".dot").touch()
        for number in range(200):
            (self.root / f"a{number:03d}").touch()
        _, page, next_page, hidden, empty = self.request(
            self.call("list", "."),
            self.call("list", ".", cursor="200"),
            self.call("list", ".", hidden=True),
            self.call("list", "Z"),
        )
        self.assertEqual(page["result"]["nextCursor"], "200")
        self.assertEqual(len(page["result"]["entries"]), 200)
        self.assertEqual(page["result"]["entries"][0], {"name": "Z", "kind": "directory"})
        self.assertEqual(page["result"]["entries"][-1]["name"], "a198")
        self.assertEqual(next_page["result"], {"entries": [{"name": "a199", "kind": "file"}]})
        self.assertEqual(hidden["result"]["entries"][1]["name"], ".dot")
        self.assertEqual(empty["result"], {"entries": []})

    def test_no_unsafe_paths_and_no_unknown_fields(self):
        paths = ["", "../other", "a/..", "/etc", "./a", "a//b", "a/", "a\0", "🍓" * 1025, None]
        calls = [self.call(method, path) for path in paths for method in ("list", "read")]
        calls += [
            self.call("list", ".", cursor=cursor)
            for cursor in ("0", "-200", "1", "20000", "../", {}, 200, None)
        ]
        calls += [
            self.call("read", "."),
            self.call("list", ".", hidden=1),
            self.call("read", "file", cwd="/"),
            self.call("list", ".", command="ls"),
            {**self.call("read", "file"), "version": 2},
        ]
        replies = self.request(*calls)[1:]
        self.assertTrue(all(reply["error"]["code"] == -32602 for reply in replies))
        self.assertNotIn(str(self.root), str(replies))

    def test_preview_boundary_and_non_text(self):
        (self.root / "🪶.txt").write_text("<b>hi!</b>\n", encoding="utf-8")
        (self.root / "empty").touch()
        (self.root / "nul").write_bytes(b"hi\0there")
        (self.root / "invalid").write_bytes(b"hi\xff")
        prefix = "a" * (files.TEXT_LIMIT - 1)
        (self.root / "huge").write_text(prefix + "🎉!", encoding="utf-8")
        (self.root / "exact").write_bytes(b"<" * files.TEXT_LIMIT)
        messages = self.request(
            *[
                self.call("read", name)
                for name in ("🪶.txt", "empty", "nul", "invalid", "huge", "exact", "missing")
            ]
        )
        text, empty, nul, invalid, huge, exact, missing = [m["result"] for m in messages[1:]]
        self.assertEqual(text["text"], "<b>hi!</b>\n")
        self.assertEqual(empty["text"], "")
        self.assertTrue(nul["binary"])
        self.assertTrue(invalid["binary"])
        self.assertTrue(huge["truncated"])
        self.assertEqual(huge["text"], prefix)
        self.assertEqual(huge["size"], files.TEXT_LIMIT + 4)
        self.assertFalse(exact["truncated"])
        self.assertEqual(len(exact["text"]), files.TEXT_LIMIT)
        self.assertEqual(missing, {"error": "missing"})

    def test_links_and_special_files_are_listed_but_never_opened(self):
        (self.root / "outside").symlink_to("..")
        (self.root / "inside").symlink_to(".")
        (self.root / "link").symlink_to("file")
        (self.root / "file").touch()
        os.mkfifo(self.root / "pipe")
        with socket.socket(socket.AF_UNIX) as sock:
            sock.bind(str(self.root / "sock"))
            _, listed, *refusals = self.request(
                self.call("list", "."),
                self.call("list", "outside"),
                self.call("read", "outside/file"),
                self.call("read", "inside/file"),
                self.call("read", "link"),
                self.call("read", "pipe"),
                self.call("read", "sock"),
            )
        kinds = {row["name"]: row["kind"] for row in listed["result"]["entries"]}
        self.assertEqual(kinds["pipe"], "special")
        self.assertEqual(kinds["sock"], "special")
        self.assertEqual(kinds["link"], "symlink")
        for reply in refusals:
            self.assertEqual(reply["result"], {"error": "unsupported"})

    def test_descriptor_survives_a_directory_swap(self):
        (self.root / "dir").mkdir()
        (self.root / "dir/file").write_bytes(b"safe")
        (self.root.parent / "file").write_bytes(b"private")
        with files.directory(self.root, ["dir"]) as fd:
            (self.root / "dir").rename(self.root / "moved")
            (self.root / "dir").symlink_to("..")
            self.assertEqual(files.preview(fd, "file")["text"], "safe")

    def test_replaced_ancestor_of_the_workspace_is_not_followed(self):
        (self.root / "dir").mkdir()
        (self.root / "dir/file").write_bytes(b"private")
        alias = self.root.parent / "alias"
        alias.symlink_to(self.root)
        call = self.call("read", "file")
        call["context"]["cwd"] = str(alias / "dir")
        self.assertEqual(self.request(call)[1]["result"], {"error": "unsupported"})

    @unittest.skipIf(os.geteuid() == 0, "root can read mode 000 files")
    def test_permission_errors_do_not_disclose_paths(self):
        locked = self.root / "locked"
        locked.mkdir()
        (self.root / "private").write_bytes(b"private")
        (self.root / "private").chmod(0)
        locked.chmod(0)
        self.addCleanup(locked.chmod, 0o700)
        responses = self.request(self.call("list", "locked"), self.call("read", "private"))
        for reply in responses[1:]:
            self.assertEqual(reply["result"], {"error": "denied"})

    def test_no_follow_even_after_a_stat(self):
        (self.root / "file").touch()
        (self.root.parent / "private").write_bytes(b"secret")
        original = os.open

        def swap(name, flags, **kwargs):
            (self.root / "file").unlink()
            (self.root / "file").symlink_to("../private")
            return original(name, flags, **kwargs)

        with (
            files.directory(self.root, []) as fd,
            patch.object(os, "open", swap),
            self.assertRaises(OSError),
        ):
            files.preview(fd, "file")

    def test_scan_and_frame_limits(self):
        (self.root / ".hidden").touch()
        (self.root / ".hidden2").touch()
        with patch.object(files, "SCAN_LIMIT", 1), files.directory(self.root, []) as fd:
            result = files.listing(fd, False, 0, files.threading.Event())
        self.assertEqual(result, {"error": "too_many"})
        with self.assertRaises(ValueError):
            next(files.frames(io.BytesIO(b"Content-Length: 1048577\r\n\r\n")))

    def test_cancel_acknowledges_original_request_without_returning_data(self):
        outcome = []

        def block(params, cancelled):
            outcome.append(cancelled.wait(2))
            return {"text": "discard this late result"}

        stream = initialize() + frame({"id": 2, "method": "extension.rpc.execute", "params": {}})
        stream += frame({"method": "$/cancelRequest", "params": {"id": 2}}) + initialize()
        with patch.object(sys, "stdin") as source, patch.object(sys, "stdout") as sink:
            source.buffer = io.BytesIO(stream)
            sink.buffer = io.BytesIO()
            with patch.object(files, "execute", block):
                files.serve()
            replies = list(files.frames(io.BytesIO(sink.buffer.getvalue())))
            self.assertEqual([m["id"] for m in replies], [1, 2, 1])
            self.assertEqual(
                replies[1],
                {"jsonrpc": "2.0", "id": 2, "error": {"code": -32603, "message": "Request failed"}},
            )
        self.assertEqual(outcome, [True])


if __name__ == "__main__":
    unittest.main()
