import 'package:test/test.dart';

void main() {
  test('passes', () {
    expect(true, isTrue);
  });

  test('fails', () {
    expect(1, equals(2));
  });
}
