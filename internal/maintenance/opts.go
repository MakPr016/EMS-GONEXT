package maintenance

import "go.mongodb.org/mongo-driver/v2/mongo/options"

func optsUpsert() *options.UpdateOneOptionsBuilder { return options.UpdateOne().SetUpsert(true) }
