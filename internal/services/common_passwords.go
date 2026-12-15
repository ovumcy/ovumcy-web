package services

import "strings"

// commonPasswords holds widely reused passwords that the composition rule
// alone accepts once capitalised ("Password1", "Qwerty123"). They head every
// public breach corpus, so a guesser tries them first; a hash on this instance
// set to one of them falls to the first handful of online attempts (OVW-012).
// Entries are lowercase and matched case-insensitively.
var commonPasswords = func() map[string]struct{} {
	set := make(map[string]struct{})
	for _, entry := range strings.Fields(`
password1 password12 password123 password1234 password12345 password123456 password01 password2 password3 password7 password9 password99 password2024 password2025 password2026
passw0rd p4ssw0rd p@ssw0rd1 passw0rd1 pa55w0rd pa55word1 password1! password123!
qwerty12 qwerty123 qwerty1234 qwerty12345 qwerty123456 qwertyui1 qwerty01 qwerty11 1qaz2wsx qazwsx123 1q2w3e4r 1q2w3e4r5t 1q2w3e4r5t6y q1w2e3r4 q1w2e3r4t5 zaq12wsx asdfgh123 asdf1234 zxcvbn123 zxcvbnm1
abc12345 abcd1234 abcde12345 abc123456 abcdef123 a1b2c3d4 aa123456 aa12345678 abc123abc
welcome1 welcome12 welcome123 welcome2024 welcome2025 welcome2026
iloveyou1 iloveyou2 iloveyou12 iloveyou123 loveyou123
admin123 admin1234 admin12345 administrator1 root1234 changeme1 changeme123 letmein1 letmein12 letmein123 default123 temp1234 test1234 test12345 testing123 secret123 master123 login123 user1234 guest123
monkey123 dragon123 football1 football12 football123 baseball1 baseball123 basketball1 soccer123 hockey123 superman1 superman123 batman123 pokemon123 starwars1 princess1 princess123 sunshine1 sunshine123 shadow123 michael1 jessica1 jennifer1 charlie123 freedom1 whatever1 trustno1 master12 summer2024 summer2025 summer2026 winter2024 winter2025 winter2026 spring2025 autumn2025 football2025 january2025 december2025
hello123 hello1234 hellokitty1 flower123 cookie123 chocolate1 butterfly1 lovely123 angel123 baby1234 mother123 family123 friends1
computer1 internet1 samsung123 google123 facebook1 apple123 microsoft1 linux123 ubuntu123
qwertyuiop1 asdfghjkl1 zxcvbnm123 mypassword1 newpassword1 mypass123 pass1234 pass12345 passpass1
ovumcy123 ovumcy2025 ovumcy2026 period123 cycle1234
`) {
		set[entry] = struct{}{}
	}
	return set
}()

// isCommonPassword ignores edge whitespace, so a padded listed password is
// refused on every path whether or not that path trims what it stores.
func isCommonPassword(password string) bool {
	_, found := commonPasswords[strings.ToLower(strings.TrimSpace(password))]
	return found
}
