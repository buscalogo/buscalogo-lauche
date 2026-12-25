# Optional production rootCA.pem (public only — never the key).
# Copy from a registry: $BUSCALOGO_HOME/data/certs/ca/rootCA.pem → rootCA.pem here before release.
#
# Troca de raiz: acrescente a nova como rootCA-2.pem (depois rootCA-3.pem…) e mantenha
# rootCA.pem. Os programas confiam em todas; a de maior número é a preferida.
#
# A cada raiz acrescentada ou retirada, atualize também esperadas.txt (impressões digitais):
# sem isso o teste falha e a publicação para. Confira com "git status" que o arquivo entrou.
