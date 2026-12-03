import 'dart:convert';
import 'dart:io';

void main(List<String> args) {
  final suites = <int, String>{};
  final tests = <int, (int, int, bool)>{};
  final totals = <String, int>{};
  final failed = <String>{};
  var sawDone = false;

  for (final raw in File(args[0]).readAsLinesSync()) {
    final line = raw.trim();
    if (!line.startsWith('{')) continue;
    final ev = jsonDecode(line) as Map<String, dynamic>;
    final t = (ev['time'] as num?)?.toInt() ?? 0;
    switch (ev['type']) {
      case 'suite':
        final s = ev['suite'] as Map<String, dynamic>;
        if (s['path'] is String) suites[(s['id'] as num).toInt()] = s['path'];
      case 'testStart':
        final m = ev['test'] as Map<String, dynamic>;
        tests[(m['id'] as num).toInt()] = ((m['suiteID'] as num).toInt(), t, (m['groupIDs'] as List).isEmpty);
      case 'testDone':
        final info = tests[(ev['testID'] as num).toInt()];
        if (info == null) continue;
        final path = suites[info.$1];
        if (path == null) continue;
        totals.putIfAbsent(path, () => 0);
        if (ev['result'] != 'success') {
          failed.add(path);
        } else if (!info.$3 && ev['skipped'] != true && t > info.$2) {
          totals[path] = totals[path]! + (t - info.$2);
        }
      case 'done':
        sawDone = true;
    }
  }
  if (!sawDone) exit(1);
  final paths = totals.keys.toList()..sort();
  File(args[1]).writeAsStringSync(paths.map((p) => '$p ${failed.contains(p) ? '-' : totals[p]}\n').join());
}
