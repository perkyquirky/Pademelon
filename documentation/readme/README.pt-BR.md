<p align="center">
  <a href="../../README.md">English</a> ·
  <a href="README.zh-Hans.md">简体中文</a> ·
  <a href="README.ja.md">日本語</a> ·
  <a href="README.ko.md">한국어</a> ·
  <a href="README.hi.md">हिन्दी</a> ·
  <a href="README.fr.md">Français</a> ·
  <a href="README.de.md">Deutsch</a> ·
  <a href="README.es.md">Español</a> ·
  <a href="README.it.md">Italiano</a> ·
  <a href="README.ru.md">Русский</a> ·
  <b>Português (Brasil)</b> ·
  <a href="README.pl.md">Polski</a> ·
  <a href="README.ar.md">العربية</a>
</p>

# Pademelon

> Esta página é um rascunho de tradução automática e ainda não foi revisada por um falante nativo. Em caso de diferença, vale a [versão em inglês](../../README.md). [Melhorias](../../CONTRIBUTING.md) são bem-vindas.

[Site](https://perkyquirky.github.io/Pademelon/) · [Demonstração com dados de exemplo](https://perkyquirky.github.io/Pademelon/demo/)

## O que é o Pademelon?

Desenvolvo o Pademelon para melhorar a experiência com máquinas virtuais libvirt/KVM no TrueNAS Scale. Hoje, os recursos do TrueNAS deixam muito a desejar.

Quero executar no máximo 5 VMs, então gosto da simplicidade de usar o que já existe, em vez de virtualizar o TrueNAS em algo como o Proxmox. Mas isso não quer dizer que a virtualização no TrueNAS precise ser ruim, principalmente quando podemos aproveitar os agentes convidados do QEMU.

![Pademelon](../../images/Screenshot.png)

## O que é um pademelon?

Um pademelon é parecido com um canguru ou um wallaby. É um marsupial nativo da Austrália. Em geral é pequeno, parecido com um quokka. Mas os pademelons são um grupo de macrópodes, enquanto o quokka é a única espécie do seu gênero.

## Por que o nome Pademelon?

Os marsupiais carregam os filhotes em uma bolsa, o que me lembra um hipervisor com uma VM rodando dentro.

Além disso, eles são uma graça.

## Recursos

Testado com convidados Windows Server 2022 e Ubuntu Server 24.04 no TrueNAS Scale 25.10.

### Monitoramento
- Lista de VMs em execução e paradas, atualizada ao vivo
- Nome do host, SO e kernel (Linux) ou build do SO (Windows)
- Configuração e uso da CPU
- Uso de memória
- Endereços IP e nomes das placas de rede
- Partições e uso das unidades, com um aviso de "disco cheio" em 90%
- Taxa de transferência de disco e rede
- Detecção e versão do agente do convidado
- Diferença do relógio, com um botão para sincronizar
- Usuários conectados ao convidado, com avisos antes de desligar, reiniciar, forçar o desligamento e restaurar
- Visualizador do XML original
- Botão de atualização manual

### Energia
- Iniciar, desligar, reiniciar, forçar o desligamento, pausar e retomar
- Reiniciar o SO convidado (sem parar a VM)
- Desligar todas as VMs

### Criação e edição de VMs
- Assistente de criação com todas as opções de VM do TrueNAS
- Criar uma VM a partir de uma ISO ou de uma imagem de disco
- Clonar, com um nome para cada disco novo
- Excluir, com os discos se você quiser
- Editar configurações e dispositivos: CD-ROM, disco, placa de rede, console VNC ou SPICE
- Adicionar a uma VM um disco a partir de uma imagem de disco
- Mover o zvol de um disco para outro dataset ou pool, com seus snapshots e tarefas

### Imagens
- Enviar do seu computador e baixar de uma URL
- Formatos: `.iso`, `.img`, `.raw`, `.qcow2`, `.qed`, `.vmdk`, `.vhdx`, `.vdi`
- Descompactação automática de downloads `.xz` e `.gz`
- Verificação SHA-256 opcional

### Snapshots e tarefas
- Lista de snapshots ZFS de cada VM
- Snapshots com congelamento do sistema de arquivos do convidado
- Restaurar e excluir
- Tarefas de snapshot agendadas, com ou sem congelamento do convidado
- Visão geral das tarefas de replicação
- Editor de agendamento com calendário e próximas execuções

### Ferramentas do convidado
- Redefinir uma senha do convidado
- Adicionar uma chave SSH
- Trim dos discos, sob demanda ou agendado

### Console
- Console VNC no navegador (noVNC), sem precisar acessar a interface web do TrueNAS
- Ajuste de qualidade para VMs com muita carga, reconexão automática após uma queda
- Colar texto na VM como pressionamentos de tecla, com 23 layouts de teclado

### Interface
- 13 idiomas: English, Español, Français, Deutsch, Português (Brasil), Italiano, Русский, Polski, हिन्दी, 简体中文, 日本語, 한국어, العربية
- Acessibilidade: uso pelo teclado, rótulos para leitores de tela, alto contraste e movimento reduzido
- 15 temas de cores, claros e escuros
- Layout para celular
- Token de login

## Do que você precisa

- Uma chave de API do TrueNAS com `FULL_ADMIN`
- Um token de login escolhido por você

Sem eles, o Pademelon só informa o que você precisa configurar. Detalhes: [documentation/access.md](../access.md).

## Primeiros passos

O Pademelon precisa do agente convidado do QEMU nas suas VMs. Você não precisa mudar nenhuma configuração do TrueNAS.

1. Instale o agente do convidado em cada VM.
2. Copie o [arquivo compose](../../docker-compose.yaml) e implante-o no NAS. Informe sua chave de API e seu token de login. Todas as opções: [docker-compose-examples.yaml](../../docker-compose-examples.yaml).
3. Abra `http://<your-nas>:8088`.

Guia passo a passo: [documentation/setup.md](../setup.md).

O Pademelon é feito para uma rede local doméstica. Não o exponha à internet.

## Documentação

Todas as páginas (em inglês): [documentation/README.md](../README.md).
