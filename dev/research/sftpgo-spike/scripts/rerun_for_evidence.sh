#!/bin/bash
# Re-run the quick client-side scripts with output captured into evidence/ (reproduction run #2)
E=/home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/evidence
S=/home/paulmataruso/Dev_Workspace/EasyFTP/research/sftpgo-spike/scripts
$S/q1_deny.sh dave davepw   2>&1 | tee $E/q1-deny-client-output.txt
$S/q1_deny.sh eve evepw     2>&1 | tee -a $E/q1-deny-client-output.txt
$S/q3_partial.sh            2>&1 | tee $E/q3-client-output.txt
$S/q3_abort50.sh            2>&1 | tee $E/q3b-client-output.txt
$S/q5_q6_trash.sh           2>&1 | tee $E/q5-q6-client-output.txt
$S/q8_interrupt.sh          2>&1 | tee $E/q8-client-output.txt
$S/q8b_interrupt_overwrite.sh 2>&1 | tee $E/q8b-client-output.txt
$S/q9_versions.sh           2>&1 | tee $E/q9-client-output.txt
$S/q9b_versions_alt.sh      2>&1 | tee $E/q9b-client-output.txt
echo RERUN-DONE
