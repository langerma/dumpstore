# dumpstore Ansible callback plugin — outputs one NDJSON line per task result.
# Ansible finds this automatically because it lives in callback_plugins/ next to the playbooks.
from __future__ import annotations
import json, sys
from ansible.plugins.callback import CallbackBase

DOCUMENTATION = '''
    name: ndjson
    type: stdout
    short_description: One JSON line per task result, flushed immediately.
    description:
      - Used by dumpstore to stream Ansible task progress line by line.
'''

class CallbackModule(CallbackBase):
    CALLBACK_TYPE = 'stdout'
    CALLBACK_NAME = 'ndjson'
    CALLBACK_NEEDS_ENABLED = False

    # Per-field cap: the op-log needs the gist, and dumpstore's reader skips
    # any line over 4 MB (#277). A verbose task (a large slurp, a long
    # command output) must not come close.
    MAX_FIELD = 64 * 1024

    @classmethod
    def _text(cls, value):
        # Modules may return a list or dict as msg (e.g. a list fail_msg);
        # emitted verbatim it didn't decode as a string and the whole step
        # was dropped (#282).
        if value is None:
            return ''
        if not isinstance(value, str):
            value = json.dumps(value) if isinstance(value, (list, dict)) else str(value)
        if len(value) > cls.MAX_FIELD:
            value = value[:cls.MAX_FIELD] + ' …[truncated]'
        return value

    def _emit(self, task_name, status, result_dict):
        msg = self._text(result_dict.get('msg'))
        stdout = self._text(result_dict.get('stdout'))
        if not msg and status in ('failed', 'ignored', 'unreachable'):
            parts = [self._text(result_dict.get('stderr')), stdout]
            msg = self._text(' '.join(p for p in parts if p).strip())
        sys.stdout.write(json.dumps({'task': task_name, 'status': status, 'msg': msg, 'stdout': stdout}) + '\n')
        sys.stdout.flush()

    def v2_runner_on_ok(self, result):
        status = 'changed' if result._result.get('changed') else 'ok'
        self._emit(result.task_name, status, result._result)

    def v2_runner_on_failed(self, result, ignore_errors=False):
        # A failure the play tolerates (ignore_errors: true) is not a failed
        # operation (#273): report it as "ignored" so the op-log doesn't show
        # it as the reason a successful run failed.
        self._emit(result.task_name, 'ignored' if ignore_errors else 'failed', result._result)

    def v2_runner_on_skipped(self, result):
        self._emit(result.task_name, 'skipped', result._result)

    def v2_runner_on_unreachable(self, result):
        self._emit(result.task_name, 'unreachable', result._result)
