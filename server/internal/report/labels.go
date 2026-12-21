// Package report builds the printable reports of the club (member list, cash
// report, outstanding fees, inventory list, membership census, invitation to
// the general meeting, voting roll, minutes of the general meeting) from
// store data and renders them as PDF (via pdfdoc) or CSV. It does no access
// checks: the caller passes only data the login may see and asks only for
// columns its role may read (see Column.Scope).
package report

import (
	"strconv"
	"strings"
	"time"
)

// Text holds the texts and number formats of one language.
type Text struct {
	Lang string
	// DateLayout formats dates (Go layout).
	DateLayout string
	decimal    string
	thousands  string
	t          map[string]string
}

// T returns the text for key, or the key itself if it is missing.
func (l Text) T(key string) string {
	if s, ok := l.t[key]; ok {
		return s
	}
	return key
}

// Date formats t in the language's date format.
func (l Text) Date(t time.Time) string { return t.Format(l.DateLayout) }

// Money formats an amount in cents with the euro sign in the language's style.
func (l Text) Money(cents int64) string {
	sign := ""
	if cents < 0 {
		sign, cents = "-", -cents
	}
	whole := strconv.FormatInt(cents/100, 10)
	var b strings.Builder
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteString(l.thousands)
		}
		b.WriteRune(r)
	}
	num := b.String() + l.decimal + pad2(cents%100)
	if l.Lang == "en" {
		return sign + "€" + num
	}
	return sign + num + " €"
}

func pad2(n int64) string {
	if n < 10 {
		return "0" + strconv.FormatInt(n, 10)
	}
	return strconv.FormatInt(n, 10)
}

var texts = map[string]Text{
	"de": {Lang: "de", DateLayout: "02.01.2006", decimal: ",", thousands: ".", t: map[string]string{
		"inventory.title": "Inventarliste", "inventory.asOf": "Stand", "inventory.none": "Keine Gegenstände im Inventar.",
		"inventory.total": "Gesamtwert", "inventory.unpriced": "Gegenstände ohne Kaufpreis", "inventory.since": "seit",
		"inventory.unknownMember": "unbekanntes Mitglied", "inventory.col.name": "Bezeichnung", "inventory.col.category": "Kategorie",
		"inventory.col.location": "Standort", "inventory.col.condition": "Zustand", "inventory.col.quantity": "Menge",
		"inventory.col.purchaseDate": "Kaufdatum", "inventory.col.price": "Kaufpreis", "inventory.col.loan": "Ausgeliehen",
		"inventory.col.lentTo": "Ausgeliehen an", "inventory.col.lentSince": "Ausgeliehen seit",
		"condition.ready": "Einsatzbereit", "condition.damaged": "Beschädigt",
		"condition.in_repair": "In Reparatur", "condition.retired": "Ausgemustert",
		"members.title": "Mitgliederliste", "period": "Zeitraum", "filter": "Gruppe/Abteilung", "all": "alle Mitglieder",
		"status": "Auswahl", "status.active": "Mitglieder im Zeitraum", "status.joined": "Eintritte im Zeitraum",
		"status.left": "Austritte im Zeitraum", "status.all": "alle Mitglieder (auch ausgetretene)",
		"created": "Erstellt am", "count": "Anzahl", "none": "Keine Mitglieder in dieser Auswahl.",
		"col.number": "Nr.", "col.name": "Name", "col.birthday": "Geburtstag", "col.entryDate": "Eintritt", "col.exitDate": "Austritt",
		"col.email": "E-Mail", "col.phone": "Telefon", "col.address": "Anschrift", "col.groups": "Gruppen", "col.sections": "Abteilungen",
		"col.roles": "Funktionen", "col.iban": "IBAN",
		"cash.title": "Kassenbericht", "opening": "Anfangsbestand", "closing": "Endbestand", "income": "Einnahmen",
		"expense": "Ausgaben", "result": "Ergebnis des Zeitraums", "total": "Summe", "uncategorized": "ohne Kategorie",
		"noBookings": "Keine Buchungen im Zeitraum.", "outstanding.title": "Offene Beiträge",
		"outstanding.none": "Keine offenen Beiträge im Zeitraum.", "col.claim": "Forderung", "col.paid": "bezahlt", "col.open": "offen",
		"census.title": "Bestandserhebung", "census.date": "Stichtag", "census.total": "Gesamt", "census.noSection": "ohne Abteilung",
		"census.noBirthday": "ohne Geburtstag", "census.col.area": "Bereich", "census.col.ageGroup": "Altersgruppe",
		"census.col.female": "weiblich", "census.col.male": "männlich", "census.col.diverse": "divers",
		"census.col.unknown": "ohne Angabe", "census.col.total": "gesamt",
		"census.band.0": "bis 6", "census.band.1": "7–14", "census.band.2": "15–18", "census.band.3": "19–26",
		"census.band.4": "27–40", "census.band.5": "41–60", "census.band.6": "ab 61",
		"voting.title": "Stimmliste", "voting.assembly": "Versammlung", "voting.date": "Versammlungstag",
		"voting.minAge": "Mindestalter", "voting.years": "Jahre", "voting.eligible": "Stimmberechtigt",
		"voting.noBirthday":     "Ohne Geburtstag – Stimmrecht prüfen",
		"voting.noBirthdayHint": "Für diese Mitglieder ist kein gültiger Geburtstag eingetragen. Vor der Stimmabgabe das Alter prüfen.",
		"voting.none":           "Keine stimmberechtigten Mitglieder.", "voting.col.number": "Nr.", "voting.col.lastName": "Name",
		"voting.col.firstName": "Vorname", "voting.col.name": "Name", "voting.col.right": "Stimmrecht",
		"voting.col.signature": "Unterschrift", "voting.right.yes": "ja", "voting.right.check": "prüfen: kein Geburtstag",
		"assembly.title": "Einladung zur Mitgliederversammlung", "assembly.date": "Datum:", "assembly.time": "Uhrzeit:",
		"assembly.timeSuffix": " Uhr", "assembly.place": "Ort:", "assembly.weekdaySep": ", ",
		"assembly.intro":  "Hiermit laden wir alle Mitglieder herzlich zur Mitgliederversammlung ein.",
		"assembly.agenda": "Tagesordnung", "assembly.agendaFollows": "Die Tagesordnung folgt.", "assembly.item": "TOP {n}",
		"assembly.signature": "Der Vorstand",
		"minutes.title":      "Protokoll der Mitgliederversammlung", "minutes.attendance": "Anwesenheit und Beschlussfähigkeit",
		"minutes.eligible": "Stimmberechtigte Mitglieder:", "minutes.present": "Anwesend:",
		"minutes.presentEligible": "davon stimmberechtigt:", "minutes.presentNoBirthday": "davon ohne Geburtstag (Stimmrecht prüfen):",
		"minutes.noAttendance": "Keine Anwesenheit erfasst.", "minutes.required": "Erforderlich: {n} anwesende Stimmberechtigte",
		"minutes.percent": " ({v} %)", "minutes.noQuorum": "Keine Mindestzahl festgelegt.",
		"minutes.quorate": "Die Versammlung ist beschlussfähig.", "minutes.notQuorate": "Die Versammlung ist nicht beschlussfähig.",
		"minutes.resolutions": "Beschlüsse", "minutes.noAgenda": "Keine Tagesordnung erfasst.", "minutes.noResolution": "Kein Beschluss.",
		"minutes.votes": "Ja: {yes}, Nein: {no}, Enthaltungen: {abstain}", "minutes.result": "Ergebnis: {outcome}",
		"minutes.outcome.adopted": "angenommen", "minutes.outcome.rejected": "abgelehnt",
		"minutes.chair": "Versammlungsleitung", "minutes.keeper": "Protokollführung",
		"sample.title":   "Beispielseite der Druckvorlage",
		"sample.intro":   "Diese Seite zeigt, wie Berichte mit der gespeicherten Druckvorlage aussehen: Logo, Vereinsname, Akzentfarbe, Schrift, Fußzeile und Seitenzahlen. Alle Inhalte sind Platzhalter.",
		"sample.heading": "Beispieltabelle", "sample.col.item": "Position", "sample.col.note": "Bemerkung",
		"sample.col.amount": "Betrag", "sample.row.1": "Beispielposition A", "sample.row.2": "Beispielposition B",
		"sample.row.3": "Beispielposition C", "sample.note": "Platzhaltertext",
		"sample.text": "Hier steht in einem Bericht der eigentliche Inhalt. Dieser Absatz ist nur ein Platzhalter und enthält keine Daten des Vereins.",
		"page":        "Seite {n} von {total}",
		"weekday.0":   "Sonntag", "weekday.1": "Montag", "weekday.2": "Dienstag", "weekday.3": "Mittwoch",
		"weekday.4": "Donnerstag", "weekday.5": "Freitag", "weekday.6": "Samstag",
	}},
	"en": {Lang: "en", DateLayout: "2006-01-02", decimal: ".", thousands: ",", t: map[string]string{
		"inventory.title": "Inventory list", "inventory.asOf": "As of", "inventory.none": "No inventory items.",
		"inventory.total": "Total value", "inventory.unpriced": "Items without purchase price", "inventory.since": "since",
		"inventory.unknownMember": "unknown member", "inventory.col.name": "Item", "inventory.col.category": "Category",
		"inventory.col.location": "Location", "inventory.col.condition": "Condition", "inventory.col.quantity": "Qty",
		"inventory.col.purchaseDate": "Purchased", "inventory.col.price": "Purchase price", "inventory.col.loan": "On loan",
		"inventory.col.lentTo": "On loan to", "inventory.col.lentSince": "On loan since",
		"condition.ready": "Ready", "condition.damaged": "Damaged",
		"condition.in_repair": "In repair", "condition.retired": "Retired",
		"members.title": "Member list", "period": "Period", "filter": "Group/section", "all": "all members",
		"status": "Selection", "status.active": "Members in the period", "status.joined": "Joined in the period",
		"status.left": "Left in the period", "status.all": "All members (including former)",
		"created": "Created", "count": "Count", "none": "No members in this selection.",
		"col.number": "No.", "col.name": "Name", "col.birthday": "Birthday", "col.entryDate": "Joined", "col.exitDate": "Left",
		"col.email": "Email", "col.phone": "Phone", "col.address": "Address", "col.groups": "Groups", "col.sections": "Sections",
		"col.roles": "Roles", "col.iban": "IBAN",
		"cash.title": "Cash report", "opening": "Opening balance", "closing": "Closing balance", "income": "Income",
		"expense": "Expenses", "result": "Result of the period", "total": "Total", "uncategorized": "uncategorised",
		"noBookings": "No bookings in the period.", "outstanding.title": "Outstanding fees",
		"outstanding.none": "No outstanding fees in the period.", "col.claim": "Amount due", "col.paid": "Paid", "col.open": "Outstanding",
		"census.title": "Membership census", "census.date": "Reference date", "census.total": "Whole club",
		"census.noSection": "without section", "census.noBirthday": "without birthday", "census.col.area": "Area",
		"census.col.ageGroup": "Age group", "census.col.female": "female", "census.col.male": "male",
		"census.col.diverse": "diverse", "census.col.unknown": "not stated", "census.col.total": "total",
		"census.band.0": "up to 6", "census.band.1": "7–14", "census.band.2": "15–18", "census.band.3": "19–26",
		"census.band.4": "27–40", "census.band.5": "41–60", "census.band.6": "61 and over",
		"voting.title": "Voting roll", "voting.assembly": "Meeting", "voting.date": "Date of the meeting",
		"voting.minAge": "Minimum age", "voting.years": "years", "voting.eligible": "Entitled to vote",
		"voting.noBirthday":     "Without birthday – check the right to vote",
		"voting.noBirthdayHint": "These members have no valid birthday on record. Check their age before they vote.",
		"voting.none":           "No members entitled to vote.", "voting.col.number": "No.", "voting.col.lastName": "Last name",
		"voting.col.firstName": "First name", "voting.col.name": "Name", "voting.col.right": "Right to vote",
		"voting.col.signature": "Signature", "voting.right.yes": "yes", "voting.right.check": "check: no birthday",
		"assembly.title": "Invitation to the general meeting", "assembly.date": "Date:", "assembly.time": "Time:",
		"assembly.timeSuffix": "", "assembly.place": "Venue:", "assembly.weekdaySep": ", ",
		"assembly.intro":  "We cordially invite all members to the general meeting.",
		"assembly.agenda": "Agenda", "assembly.agendaFollows": "The agenda will follow.", "assembly.item": "Item {n}",
		"assembly.signature": "The board",
		"minutes.title":      "Minutes of the general meeting", "minutes.attendance": "Attendance and quorum",
		"minutes.eligible": "Members entitled to vote:", "minutes.present": "Present:",
		"minutes.presentEligible": "of them entitled to vote:", "minutes.presentNoBirthday": "of them without birthday (check the right to vote):",
		"minutes.noAttendance": "No attendance recorded.", "minutes.required": "Required: {n} members entitled to vote present",
		"minutes.percent": " ({v}%)", "minutes.noQuorum": "No quorum set.",
		"minutes.quorate": "The meeting has a quorum.", "minutes.notQuorate": "The meeting does not have a quorum.",
		"minutes.resolutions": "Resolutions", "minutes.noAgenda": "No agenda recorded.", "minutes.noResolution": "No resolution.",
		"minutes.votes": "Yes: {yes}, No: {no}, Abstentions: {abstain}", "minutes.result": "Result: {outcome}",
		"minutes.outcome.adopted": "adopted", "minutes.outcome.rejected": "rejected",
		"minutes.chair": "Chair of the meeting", "minutes.keeper": "Keeper of the minutes",
		"sample.title":   "Sample page of the print template",
		"sample.intro":   "This page shows how reports look with the saved print template: logo, club name, accent colour, font, footer and page numbers. All content is placeholder text.",
		"sample.heading": "Sample table", "sample.col.item": "Item", "sample.col.note": "Note",
		"sample.col.amount": "Amount", "sample.row.1": "Sample item A", "sample.row.2": "Sample item B",
		"sample.row.3": "Sample item C", "sample.note": "Placeholder text",
		"sample.text": "In a report, the actual content goes here. This paragraph is only a placeholder and contains no club data.",
		"page":        "Page {n} of {total}",
		"weekday.0":   "Sunday", "weekday.1": "Monday", "weekday.2": "Tuesday", "weekday.3": "Wednesday",
		"weekday.4": "Thursday", "weekday.5": "Friday", "weekday.6": "Saturday",
	}},
	"fr": {Lang: "fr", DateLayout: "02/01/2006", decimal: ",", thousands: " ", t: map[string]string{
		"inventory.title": "Liste d'inventaire", "inventory.asOf": "État au", "inventory.none": "Aucun objet dans l'inventaire.",
		"inventory.total": "Valeur totale", "inventory.unpriced": "Objets sans prix d'achat", "inventory.since": "depuis le",
		"inventory.unknownMember": "membre inconnu", "inventory.col.name": "Désignation", "inventory.col.category": "Catégorie",
		"inventory.col.location": "Emplacement", "inventory.col.condition": "État", "inventory.col.quantity": "Qté",
		"inventory.col.purchaseDate": "Date d'achat", "inventory.col.price": "Prix d'achat", "inventory.col.loan": "Prêté",
		"inventory.col.lentTo": "Prêté à", "inventory.col.lentSince": "Prêté depuis le",
		"condition.ready": "Opérationnel", "condition.damaged": "Endommagé",
		"condition.in_repair": "En réparation", "condition.retired": "Réformé",
		"members.title": "Liste des membres", "period": "Période", "filter": "Groupe/section", "all": "tous les membres",
		"status": "Sélection", "status.active": "Membres pendant la période", "status.joined": "Adhésions pendant la période",
		"status.left": "Départs pendant la période", "status.all": "Tous les membres (anciens compris)",
		"created": "Créé le", "count": "Nombre", "none": "Aucun membre dans cette sélection.",
		"col.number": "N°", "col.name": "Nom", "col.birthday": "Date de naissance", "col.entryDate": "Adhésion", "col.exitDate": "Départ",
		"col.email": "E-mail", "col.phone": "Téléphone", "col.address": "Adresse", "col.groups": "Groupes", "col.sections": "Sections",
		"col.roles": "Fonctions", "col.iban": "IBAN",
		"cash.title": "Rapport de caisse", "opening": "Solde initial", "closing": "Solde final", "income": "Recettes",
		"expense": "Dépenses", "result": "Résultat de la période", "total": "Total", "uncategorized": "sans catégorie",
		"noBookings": "Aucune écriture pendant la période.", "outstanding.title": "Cotisations impayées",
		"outstanding.none": "Aucune cotisation impayée pendant la période.", "col.claim": "Montant dû", "col.paid": "Payé",
		"col.open":     "Restant dû",
		"census.title": "Recensement des membres", "census.date": "Date de référence", "census.total": "Ensemble du club",
		"census.noSection": "sans section", "census.noBirthday": "sans date de naissance", "census.col.area": "Périmètre",
		"census.col.ageGroup": "Tranche d'âge", "census.col.female": "féminin", "census.col.male": "masculin",
		"census.col.diverse": "divers", "census.col.unknown": "non précisé", "census.col.total": "total",
		"census.band.0": "jusqu'à 6", "census.band.1": "7–14", "census.band.2": "15–18", "census.band.3": "19–26",
		"census.band.4": "27–40", "census.band.5": "41–60", "census.band.6": "61 et plus",
		"voting.title": "Liste d'émargement des votants", "voting.assembly": "Assemblée", "voting.date": "Date de l'assemblée",
		"voting.minAge": "Âge minimum", "voting.years": "ans", "voting.eligible": "Membres ayant le droit de vote",
		"voting.noBirthday":     "Sans date de naissance – vérifier le droit de vote",
		"voting.noBirthdayHint": "Aucune date de naissance valide n'est enregistrée pour ces membres. Vérifier leur âge avant le vote.",
		"voting.none":           "Aucun membre n'a le droit de vote.", "voting.col.number": "N°", "voting.col.lastName": "Nom",
		"voting.col.firstName": "Prénom", "voting.col.name": "Nom", "voting.col.right": "Droit de vote",
		"voting.col.signature": "Signature", "voting.right.yes": "oui", "voting.right.check": "à vérifier : pas de date de naissance",
		"assembly.title": "Convocation à l'assemblée générale", "assembly.date": "Date :", "assembly.time": "Heure :",
		"assembly.timeSuffix": "", "assembly.place": "Lieu :", "assembly.weekdaySep": " ",
		"assembly.intro":  "Nous invitons cordialement tous les membres à l'assemblée générale.",
		"assembly.agenda": "Ordre du jour", "assembly.agendaFollows": "L'ordre du jour suivra.", "assembly.item": "Point {n}",
		"assembly.signature": "Le comité directeur",
		"minutes.title":      "Procès-verbal de l'assemblée générale", "minutes.attendance": "Présence et quorum",
		"minutes.eligible": "Membres ayant le droit de vote :", "minutes.present": "Présents :",
		"minutes.presentEligible": "dont ayant le droit de vote :", "minutes.presentNoBirthday": "dont sans date de naissance (droit de vote à vérifier) :",
		"minutes.noAttendance": "Aucune présence enregistrée.", "minutes.required": "Requis : {n} membres présents ayant le droit de vote",
		"minutes.percent": " ({v} %)", "minutes.noQuorum": "Aucun quorum fixé.",
		"minutes.quorate": "L'assemblée peut valablement délibérer.", "minutes.notQuorate": "L'assemblée ne peut pas valablement délibérer.",
		"minutes.resolutions": "Résolutions", "minutes.noAgenda": "Aucun ordre du jour enregistré.", "minutes.noResolution": "Aucune résolution.",
		"minutes.votes": "Pour : {yes}, contre : {no}, abstentions : {abstain}", "minutes.result": "Résultat : {outcome}",
		"minutes.outcome.adopted": "adoptée", "minutes.outcome.rejected": "rejetée",
		"minutes.chair": "Président de séance", "minutes.keeper": "Secrétaire de séance",
		"sample.title":   "Page d'exemple du modèle d'impression",
		"sample.intro":   "Cette page montre l'aspect des rapports avec le modèle d'impression enregistré : logo, nom du club, couleur d'accent, police, pied de page et numéros de page. Tout le contenu est fictif.",
		"sample.heading": "Tableau d'exemple", "sample.col.item": "Poste", "sample.col.note": "Remarque",
		"sample.col.amount": "Montant", "sample.row.1": "Poste d'exemple A", "sample.row.2": "Poste d'exemple B",
		"sample.row.3": "Poste d'exemple C", "sample.note": "Texte fictif",
		"sample.text": "Dans un rapport, le contenu proprement dit figure ici. Ce paragraphe n'est qu'un texte fictif et ne contient aucune donnée du club.",
		"page":        "Page {n} sur {total}",
		"weekday.0":   "dimanche", "weekday.1": "lundi", "weekday.2": "mardi", "weekday.3": "mercredi",
		"weekday.4": "jeudi", "weekday.5": "vendredi", "weekday.6": "samedi",
	}},
}

// Labels returns the texts of a language (de, en, fr); others fall back to English.
func Labels(lang string) Text {
	if l, ok := texts[lang]; ok {
		return l
	}
	return texts["en"]
}
