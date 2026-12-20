package main

import (
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/joho/godotenv"
)

func mustEnv(key string) string {
	val := strings.TrimSpace(os.Getenv(key))
	if val == "" {
		log.Fatalf("missing required env var: %s", key)
	}
	return val
}

func auditGuild(s *discordgo.Session, store *Store, guildID string) {
	active, err := store.GetActiveLinks()
	if err != nil || len(active) == 0 {
		return
	}

	present := make(map[string]bool)
	after := ""
	for {
		// https://discord.com/developers/docs/resources/guild#list-guild-members
		members, err := s.GuildMembers(guildID, after, 1000)
		if err != nil {
			log.Printf("audit aborted: failed to list guild members: %v", err)
			return
		}
		if len(members) == 0 {
			break
		}
		for _, m := range members {
			present[m.User.ID] = true
		}
		if len(members) < 1000 {
			break
		}
		after = members[len(members)-1].User.ID
	}

	for _, l := range active {
		if !present[l.DiscordID] {
			_ = store.EnqueueDewhitelist(l.DiscordID, l.MCUUID, l.MCName, "audit_missing")
		}
	}
}

func processPending(s *discordgo.Session, store *Store, pelican *PelicanClient, logChannelID string, dewhitelistCmd string) {
	pending, err := store.GetPending()
	if err != nil {
		return
	}
	for _, p := range pending {
		name, err := LookupMojangName(p.MCUUID)
		if err != nil || name == "" {
			name = p.MCName
		}
		if err := pelican.SendCommand(dewhitelistCmd + " " + name); err != nil {
			log.Printf("dewhitelist %s failed (attempt %d): %v", name, p.Attempts+1, err)
			_ = store.IncrementAttempt(p.ID)
			continue
		}
		_ = store.DeletePending(p.ID)
		_ = store.MarkDewhitelisted(p.DiscordID)
		log.Printf("dewhitelisted %s (%s) reason=%s", name, p.DiscordID, p.Reason)
		if logChannelID != "" {
			// https://discord.com/developers/docs/resources/message#create-message
			_, _ = s.ChannelMessageSend(logChannelID, fmt.Sprintf("Auto-dewhitelisted **%s** (<@%s>) — `%s`", name, p.DiscordID, p.Reason))
		}
	}
}

func main() {
	_ = godotenv.Load()

	token := mustEnv("DISCORD_TOKEN")
	guildID := mustEnv("GUILD_ID")
	pelican := &PelicanClient{
		BaseURL:  mustEnv("PELICAN_URL"),
		APIKey:   mustEnv("PELICAN_API_KEY"),
		ServerID: mustEnv("PELICAN_SERVER_ID"),
	}
	dbPath := strings.TrimSpace(os.Getenv("DB_PATH"))
	if dbPath == "" {
		dbPath = "gatekeeper.db"
	}
	logChannelID := strings.TrimSpace(os.Getenv("LOG_CHANNEL_ID"))
	dewhitelistCmd := strings.TrimSpace(os.Getenv("DEWHITELIST_CMD"))
	if dewhitelistCmd == "" {
		dewhitelistCmd = "dewhitelist"
	}

	store, err := OpenStore(dbPath)
	if err != nil {
		log.Fatalf("sqlite error: %v", err)
	}
	defer store.Close()

	dg, err := discordgo.New("Bot " + token)
	if err != nil {
		log.Fatalf("discord session error: %v", err)
	}
	dg.Identify.Intents = discordgo.IntentsGuilds | discordgo.IntentsGuildMembers

	dg.AddHandler(func(s *discordgo.Session, i *discordgo.InteractionCreate) {
		if i.Type != discordgo.InteractionApplicationCommand || i.ApplicationCommandData().Name != "add" {
			return
		}
		// https://discord.com/developers/docs/interactions/receiving-and-responding#create-interaction-response
		_ = s.InteractionRespond(i.Interaction, &discordgo.InteractionResponse{
			Type: discordgo.InteractionResponseDeferredChannelMessageWithSource,
			Data: &discordgo.InteractionResponseData{Flags: discordgo.MessageFlagsEphemeral},
		})
		reply := func(msg string) {
			_, _ = s.InteractionResponseEdit(i.Interaction, &discordgo.WebhookEdit{Content: &msg})
		}

		var mcName, discordID string
		for _, opt := range i.ApplicationCommandData().Options {
			if opt.Name == "mc_name" {
				mcName = strings.TrimSpace(opt.StringValue())
			} else if opt.Name == "discord_user" {
				discordID = opt.UserValue(s).ID
			}
		}

		if discordID == "" {
			// https://discord.com/developers/docs/resources/channel#get-channel
			ch, err := s.Channel(i.ChannelID)
			if err == nil && ch.ParentID != "" {
				// https://discord.com/developers/docs/resources/message#get-channel-message
				if parentMsg, err := s.ChannelMessage(ch.ParentID, ch.ID); err == nil && parentMsg.Author != nil && !parentMsg.Author.Bot {
					discordID = parentMsg.Author.ID
				}
			}
			if discordID == "" {
				reply("Error: could not detect applicant; pass `discord_user` explicitly.")
				return
			}
		}

		uuid, canonicalName, err := LookupMojangUUID(mcName)
		if err != nil {
			reply(fmt.Sprintf("Mojang lookup failed for `%s`: %v", mcName, err))
			return
		}
		if err := store.UpsertLink(discordID, uuid, canonicalName); err != nil {
			reply(fmt.Sprintf("Database error: %v", err))
			return
		}
		if err := pelican.SendCommand("whitelist add " + canonicalName); err != nil {
			reply(fmt.Sprintf("Linked **%s** (`%s`) to <@%s>, but Pelican failed: %v", canonicalName, uuid, discordID, err))
			return
		}
		reply(fmt.Sprintf("Whitelisted **%s** (`%s`) and linked to <@%s>.", canonicalName, uuid, discordID))
	})

	dg.AddHandler(func(s *discordgo.Session, m *discordgo.GuildMemberRemove) {
		if m.GuildID != guildID || m.User == nil {
			return
		}
		active, err := store.GetActiveLinks()
		if err != nil {
			return
		}
		for _, l := range active {
			if l.DiscordID == m.User.ID {
				_ = store.EnqueueDewhitelist(l.DiscordID, l.MCUUID, l.MCName, "left_discord")
				break
			}
		}
	})

	if err := dg.Open(); err != nil {
		log.Fatalf("discord connect error: %v", err)
	}
	defer dg.Close()

	var adminPerm int64 = discordgo.PermissionManageServer
	// https://discord.com/developers/docs/interactions/application-commands#create-guild-application-command
	_, err = dg.ApplicationCommandCreate(dg.State.User.ID, guildID, &discordgo.ApplicationCommand{
		Name:                     "add",
		Description:              "Silently whitelist a Minecraft player and link their Discord account",
		DefaultMemberPermissions: &adminPerm,
		Options: []*discordgo.ApplicationCommandOption{
			{Type: discordgo.ApplicationCommandOptionString, Name: "mc_name", Description: "Minecraft username", Required: true},
			{Type: discordgo.ApplicationCommandOptionUser, Name: "discord_user", Description: "Discord user (auto-detected in threads)", Required: false},
		},
	})
	if err != nil {
		log.Fatalf("command register error: %v", err)
	}

	auditGuild(dg, store, guildID)
	processPending(dg, store, pelican, logChannelID, dewhitelistCmd)

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)

	auditTicker := time.NewTicker(10 * time.Minute)
	defer auditTicker.Stop()
	workerTicker := time.NewTicker(30 * time.Second)
	defer workerTicker.Stop()

	log.Println("derexsmp-gatekeeper running")
	for {
		select {
		case <-auditTicker.C:
			auditGuild(dg, store, guildID)
		case <-workerTicker.C:
			processPending(dg, store, pelican, logChannelID, dewhitelistCmd)
		case <-stop:
			return
		}
	}
}
