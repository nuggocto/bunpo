import 'package:test/test.dart';

void main() {
  test('passes', () {
    expect(true, isTrue);
  });

  test('is skipped', () {}, skip: 'skipped on purpose');
}
