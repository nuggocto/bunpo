import 'package:test/test.dart';

void main() {
  test('waits', () async {
    await Future<void>.delayed(const Duration(milliseconds: 150));
    expect(true, isTrue);
  });
}
