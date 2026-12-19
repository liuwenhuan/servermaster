# ServerMaster

**Um software de desktop gratuito e de código aberto: monitore e mantenha todos os seus VPS em uma só janela, com os dados apenas no seu próprio computador.**

[English](README.md) | [简体中文](README.zh-CN.md) | [繁體中文](README.zh-TW.md) | [Español](README.es.md) | Português | [Русский](README.ru.md)

O ServerMaster se conecta aos seus servidores por SSH e não exige que você instale nada neles antes. A lista de servidores, os custos e as configurações ficam no seu computador; senhas de login, senhas de chaves privadas e API Keys de modelos são guardadas apenas no chaveiro do sistema. Funciona no Windows x64, macOS (Intel e Apple Silicon), Linux (deb, rpm, AppImage) e Android.

![Visão geral dos hosts, com a rota de retorno das três operadoras nos cartões](docs/screenshots/overview-net.png)

## Recursos

- **Visão geral dos servidores**: visualização em cartões e em lista, mostrando CPU, memória, disco, tráfego, velocidade de rede e tempo de atividade; o que passa do limite é marcado como "Needs attention" (precisa de atenção), e o topo resume "N things need attention"; agrupamento por nome, país e provedor, com ordem ajustável por arrastar.
- **Rota de retorno das três operadoras**: opcionalmente, mostra nos cartões a rota de retorno das três operadoras da China (China Telecom, China Unicom e China Mobile), além da variação de latência e perda de pacotes (desativado por padrão; antes de ativar, o aplicativo pede o seu consentimento).
- **Terminal SSH**: integrado à janela principal, com reconexão automática após queda de rede e tmux opcional para manter a sessão; pode ser destacado em uma janela própria, que usa abas.
- **Transferência de arquivos**: janela em dois painéis, com envio, download e cópia entre o seu computador e servidores, e entre servidores, com fila de transferência e verificação de tamanho e SHA-256.
- **Execução em lote e modelos de comandos**: execute comandos em um ou vários servidores ao mesmo tempo, com confirmação por nível (somente leitura, risco médio, risco alto); há comandos prontos para atualizar o sistema, instalar software, limpar logs, ver o disco e mais, e você também pode escrever os seus.
- **Testes de rede**: latência e perda de pacotes, rota de retorno, teste de largura de banda, benchmark de desempenho, desbloqueio de streaming e verificação de pureza do IP.
- **Assistente de IA**: consulte o estado, diagnostique problemas e processe em lote em linguagem natural; operações de alteração pedem a sua confirmação antes; informações sensíveis são substituídas por marcadores no seu computador e não são enviadas ao modelo.
- **Custos e renovações**: registre preço, ciclo, data de vencimento e franquia de tráfego, receba notificações do sistema no vencimento e quando o tráfego excede o limite, com conversão automática entre várias moedas.
- **Serviço de monitoramento do host (opcional)**: instale um registrador leve no servidor, que mantém tráfego, interrupções de conectividade e mudanças de rota mesmo enquanto o aplicativo está fechado.
- **Outros**: jump host e proxy (SOCKS5, HTTP), importação de ~/.ssh/config, exportação e importação criptografadas da configuração, dois modos (visualizar e gerenciar), aparência clara, escura e Liquid Glass, plugins, acesso por MCP e linha de comando, interface para celular.

![Terminal SSH](docs/screenshots/term.png)

![Transferência de arquivos em dois painéis](docs/screenshots/files.png)

![Testes de rede](docs/screenshots/tests.png)

## Instalação

Baixe da página de versões o instalador do seu sistema: <https://github.com/liuwenhuan/servermaster/releases>

| Sistema | Instalador |
|---|---|
| Windows x64 | Instalador, ou o ServerMaster.exe sem instalação |
| macOS Intel / Apple Silicon | dmg (escolha conforme o tipo de chip) |
| Linux deb | `sudo apt install ./servermaster_<version>_amd64.deb` |
| Linux rpm | `sudo dnf install ./servermaster-<version>-1.x86_64.rpm` |
| Linux AppImage | `chmod +x ServerMaster*.AppImage && ./ServerMaster*.AppImage` |
| Android | apk |

## Início rápido

1. Instale e abra o ServerMaster.
2. Na barra de ferramentas, clique em "Add server" (Adicionar servidor; Ctrl N) e preencha nome, host, porta, usuário e forma de login (senha, chave privada ou ssh-agent).
3. Clique em "Test connection" (Testar conexão) e, se der certo, em "Save" (Salvar); o host aparece na visão geral.
4. Clique no botão de terminal do cartão para abrir o terminal SSH, ou em "More actions" (Mais ações) para ver os detalhes.
5. Em "Settings › AI assistant" (Configurações › Assistente de IA), adicione um modelo compatível com a interface da OpenAI (um serviço em nuvem ou o Ollama local) e você já pode perguntar "Which servers need attention right now?" (Quais servidores precisam de atenção agora?).

A interface do aplicativo está disponível em chinês e inglês.

## Limites de segurança do assistente de IA

![Cartão de confirmação antes de o assistente atualizar em lote](docs/screenshots/ai-confirm.png)

- Cada ação tem um nível de risco: somente leitura, risco médio (criar e alterar) e risco alto (excluir, sobrescrever, alterar credenciais). Em cada conversa é possível escolher entre três níveis de execução automática: confirmar tudo, somente leitura automática e também risco médio; o risco alto sempre pergunta a você, e exige ainda uma segunda confirmação.
- O conteúdo enviado a modelos em nuvem é anonimizado antes, no seu computador: IP do servidor, nome do host, usuário, senha, chave privada, token e similares são trocados por marcadores, e só são restaurados no seu computador quando o comando é enviado ao servidor. Modelos locais (como o Ollama) não passam por anonimização, e os dados não saem da máquina.
- Quando o assistente precisa de uma senha, o aplicativo mostra uma caixa de entrada; o modelo recebe só um marcador, e o valor real não é enviado ao modelo nem entra no histórico da conversa.
- O assistente não pode alterar a política de aprovação, os tokens de acesso nem a chave do MCP, não vê nenhuma senha, chave ou token e também não pode ler arquivos protegidos, como chaves e credenciais.
- O acesso opcional por MCP e linha de comando vem desativado; você precisa ativá-lo e criar um token de acesso, e ele também passa pela classificação de risco e pelas confirmações.

## Compilar a partir do código-fonte

É necessária a toolchain do Go. Só o `app-mygo/` é mantido.

```bash
cd app-mygo
go vet ./... && go test ./...
go tool mygo build        # a saída fica em build/<sistema>-<arquitetura>/servermaster
```

## Estrutura do repositório

| Caminho | Conteúdo |
|---|---|
| `app-mygo/` | O aplicativo em si (Go + mygo GUI): interface, registro de ações, SSH, monitoramento, assistente etc. |
| `shared/` | Regras, dados de teste, tokens de design e modelos de comandos prontos |
| `website/` | Site do projeto e arquivos-fonte do manual em vários idiomas |
| `docs/` | Documentação e capturas de tela |

Para instruções de uso, consulte o manual online; os arquivos-fonte dele também estão no diretório `website/`.

## Contribuir

Issues e Pull Requests são bem-vindos em <https://github.com/liuwenhuan/servermaster>. Ao adicionar um recurso, registre-o como uma "ação" em `app-mygo/internal/actions`; assim o assistente, o MCP e a linha de comando passam a oferecê-lo automaticamente.
