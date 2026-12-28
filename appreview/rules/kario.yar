// Kario's malware rules for the store's review (appreview, 33-app-guidelines.md
// §2.1), written for Kario's packages and licensed as the rest of the tree
// (Apache-2.0). A match puts the submission in front of a reviewer with the
// rule, the file and the strings it found.

rule eicar_test_file : test
{
    meta:
        description = "the EICAR anti-virus test file: the check works"
    strings:
        $a = "EICAR-STANDARD-ANTIVIRUS-TEST-FILE"
        $b = "X5O!P%@AP[4\\PZX54(P^)7CC)7}"
    condition:
        all of them and filesize < 256
}

rule coin_miner : miner
{
    meta:
        description = "mines cryptocurrency: a mining pool protocol or a known miner"
    strings:
        $pool1 = "stratum+tcp://" nocase
        $pool2 = "stratum+ssl://" nocase
        $pool3 = "stratum2+tcp://" nocase
        $m1 = "xmrig" nocase fullword
        $m2 = "cryptonight" nocase
        $m3 = "randomx" nocase fullword
        $m4 = "coinhive" nocase
        $m5 = "nicehash" nocase
        $m6 = "\"mining.subscribe\""
        $m7 = "\"mining.authorize\""
    condition:
        any of ($pool*) or 2 of ($m*)
}

rule reverse_shell : backdoor
{
    meta:
        description = "opens a shell for someone else: a reverse shell's command line"
    strings:
        $a = "/bin/sh -i"
        $b = /bash -i >& ?\/dev\/tcp\//
        $c = /nc(at)? (-[a-z]+ )*-e \/bin\/(ba)?sh/
        $d = "mkfifo /tmp/"
        $e = "/dev/tcp/"
        $f = "socat exec:"
    condition:
        $b or $c or $f or ($d and ($a or $e))
}

rule elf_dropper : dropper
{
    meta:
        description = "carries a program to write out and run: an ELF file inside another file, executable permission set at run time"
    strings:
        $chmod = "chmod +x" nocase
        $chmod2 = "chmod 755" nocase
        $tmp = "/data/local/tmp/"
        $tmp2 = "/dev/shm/"
        $elf = { 7F 45 4C 46 02 01 01 }
    condition:
        uint32(0) != 0x464C457F and $elf and any of ($chmod*) and any of ($tmp*)
}

rule sms_fraud : fraud
{
    meta:
        description = "sends texts the user does not see: premium-rate subscription keywords with sending and hiding"
    strings:
        $send = "sms.send" nocase
        $hide1 = "deleteSentMessage" nocase
        $hide2 = "abortBroadcast" nocase
        $kw1 = "premium" nocase fullword
        $kw2 = "subscribe" nocase fullword
    condition:
        $send and any of ($hide*) and any of ($kw*)
}
